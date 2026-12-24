package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/embed/ollama"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
)

// embedServer answers POST /api/embed with the fake embedder's vectors.
type embedServer struct {
	*httptest.Server
	down     atomic.Bool
	requests atomic.Int64
}

func newEmbedServer(t *testing.T) *embedServer {
	t.Helper()
	s := &embedServer{}
	fk := fake.New()
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		if s.down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		var req struct {
			Input []string `json:"input"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/embed" || json.NewDecoder(r.Body).Decode(&req) != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		vecs, err := fk.Embed(r.Context(), embed.Document, req.Input)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": vecs})
	}))
	t.Cleanup(s.Close)
	return s
}

// newEmbedEnv is an initialised project whose configuration holds embeddings
// and no automatic processing, so queued owners stay queued until a test runs a pass.
func newEmbedEnv(t *testing.T, embeddings string) *planEnv {
	t.Helper()
	return newProjectEnv(t, "embeddings:\n"+embeddings+"processor:\n  auto: false\n")
}

// newProjectEnv is an initialised project with yaml as its project configuration.
func newProjectEnv(t *testing.T, yaml string) *planEnv {
	t.Helper()
	e := newPlanEnv(t)
	path := config.ProjectPath(e.rt.WorkDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return e
}

func newOllamaEnv(t *testing.T, baseURL string) *planEnv {
	t.Helper()
	return newEmbedEnv(t, fmt.Sprintf("  provider: ollama\n  ollama:\n    base_url: %q\n", baseURL))
}

func newKeywordEnv(t *testing.T) *planEnv {
	t.Helper()
	return newEmbedEnv(t, "  provider: none\n")
}

// process makes one processor pass over the project's index inbox, ignoring
// waits, with the embedder its configuration names.
func (e *planEnv) process() {
	e.t.Helper()
	ctx := context.Background()
	a, err := openApp(ctx, e.rt, globalFlags(e.t, e.rt))
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	cfg := a.cfg.Embeddings
	idx := &search.Index{
		Embedder: ollama.FromConfig(cfg),
		Chunker:  search.Chunker{MaxChars: cfg.Chunk.MaxChars, OverlapChars: cfg.Chunk.OverlapChars},
		Timeout:  cfg.Timeout,
	}
	p, err := processor.New(processor.Options{Store: a.local.st, ProjectID: a.local.project.Project.ID, Indexer: idx})
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := p.Once(ctx, processor.PassOptions{RetryNow: true}); err != nil {
		e.t.Fatalf("processor pass: %v", err)
	}
}

func (e *planEnv) stderr() string { return e.errOut.String() }

func hitIDs(v service.SearchView) []string {
	ids := make([]string, len(v.Hits))
	for i, h := range v.Hits {
		ids[i] = h.ID
	}
	return ids
}

func TestSearchVector(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newOllamaEnv(t, srv.URL)
	e.mustRun("initiative", "create", "Alpha")
	e.mustRun("doc", "create", "Migrations", "--kind", "note", "--initiative", "I-1", "--body", "how the sqlite migrations run")
	e.mustRun("doc", "create", "Weather", "--kind", "note", "--body", "rain and sun all week")
	e.mustRun("initiative", "create", "Beta")
	e.mustRun("doc", "create", "Old migrations", "--kind", "note", "--initiative", "I-2", "--body", "sqlite migrations of the past")
	e.mustRun("initiative", "archive", "I-2", "--promote", "none")
	e.process()

	t.Run("ranks by meaning", func(t *testing.T) {
		out := e.mustRun("search", "migrations", "for", "sqlite")
		lines := strings.Split(out, "\n")
		if lines[0] != "mode: vector" {
			t.Errorf("first line = %q, want mode: vector", lines[0])
		}
		if !strings.HasPrefix(lines[1], "D-1  document  Migrations  (I-1)  ") {
			t.Errorf("first hit = %q, want D-1 first", lines[1])
		}
		if !strings.HasPrefix(lines[2], "    ") || strings.Contains(lines[2], "\n") {
			t.Errorf("snippet line = %q, want one indented line", lines[2])
		}
	})

	t.Run("json", func(t *testing.T) {
		var v service.SearchView
		e.mustJSON(&v, "search", "migrations", "for", "sqlite")
		if v.Mode != "vector" || len(v.Hits) == 0 || v.Hits[0].ID != "D-1" || v.Hits[0].Kind != "document" || v.Hits[0].InitiativeID != "I-1" {
			t.Errorf("view = %+v", v)
		}
	})

	t.Run("kind", func(t *testing.T) {
		var v service.SearchView
		e.mustJSON(&v, "search", "migrations", "--kind", "task")
		if len(v.Hits) != 0 {
			t.Errorf("hits = %v, want none", hitIDs(v))
		}
		if out := e.mustRun("search", "migrations", "--kind", "task"); !strings.HasSuffix(out, "no results\n") {
			t.Errorf("output = %q, want no results", out)
		}
		e.mustJSON(&v, "search", "migrations", "--kind", "document,task")
		if len(v.Hits) == 0 || v.Hits[0].ID != "D-1" {
			t.Errorf("hits = %v, want D-1 first", hitIDs(v))
		}
		if _, err := e.run("search", "migrations", "--kind", "note"); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("err = %v, want ErrInvalid", err)
		}
	})

	t.Run("limit", func(t *testing.T) {
		var v service.SearchView
		e.mustJSON(&v, "search", "migrations", "--limit", "1")
		if len(v.Hits) != 1 || v.Hits[0].ID != "D-1" {
			t.Errorf("hits = %v, want only D-1", hitIDs(v))
		}
	})

	t.Run("initiative", func(t *testing.T) {
		var v service.SearchView
		e.mustJSON(&v, "search", "migrations", "--initiative", "I-1")
		if len(v.Hits) == 0 {
			t.Fatal("no hits")
		}
		for _, h := range v.Hits {
			if h.InitiativeID != "I-1" {
				t.Errorf("hit %s is in %q, want I-1", h.ID, h.InitiativeID)
			}
		}
	})

	t.Run("archived", func(t *testing.T) {
		var v service.SearchView
		e.mustJSON(&v, "search", "migrations")
		if ids := hitIDs(v); contains(ids, "D-3") {
			t.Errorf("hits = %v, want no archived D-3", ids)
		}
		e.mustJSON(&v, "search", "migrations", "--archived")
		if ids := hitIDs(v); !contains(ids, "D-3") {
			t.Errorf("hits = %v, want archived D-3", ids)
		}
	})
}

func contains(ids []string, id string) bool {
	for _, have := range ids {
		if have == id {
			return true
		}
	}
	return false
}

func TestSearchErrors(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newOllamaEnv(t, srv.URL)

	t.Run("blank query", func(t *testing.T) {
		for _, args := range [][]string{{"search", " "}, {"search"}} {
			if _, err := e.run(args...); err == nil {
				t.Errorf("%q: err = nil, want a usage error", args)
			}
		}
		if _, err := e.run("search", " "); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("err = %v, want ErrInvalid", err)
		}
	})

	e.mustRun("doc", "create", "Migrations", "--kind", "note", "--body", "how the sqlite migrations run")
	e.process()
	srv.down.Store(true)
	e.mustRun("doc", "create", "Later", "--kind", "note", "--body", "written while ollama was away")
	if got := e.stderr(); got != "" {
		t.Errorf("write stderr = %q, want empty", got)
	}

	_, err := e.run("search", "migrations")
	if !errors.Is(err, embed.ErrUnavailable) || !strings.Contains(err.Error(), "embeddings.provider") {
		t.Errorf("down: err = %v, want ErrUnavailable with the provider hint", err)
	}

	srv.down.Store(false)
	e.mustRun("search", "migrations")

	// Chunks exist but none is embedded for the model.
	srv.down.Store(true)
	e2 := newOllamaEnv(t, srv.URL)
	e2.mustRun("doc", "create", "Migrations", "--kind", "note", "--body", "how the sqlite migrations run")
	srv.down.Store(false)
	_, err = e2.run("search", "migrations")
	if err == nil || !strings.Contains(err.Error(), "index") || errors.Is(err, embed.ErrUnavailable) {
		t.Fatalf("not indexed: err = %v, want the index hint", err)
	}
	e2.mustRun("index")
	if out := e2.mustRun("search", "migrations"); !strings.Contains(out, "D-1") {
		t.Errorf("after index: output = %q, want D-1", out)
	}
}

func TestSearchKeywordMode(t *testing.T) {
	t.Parallel()
	e := newKeywordEnv(t)
	e.mustRun("doc", "create", "Migrations", "--kind", "note", "--body", "how the sqlite migrations run")
	if got := e.stderr(); got != "" {
		t.Errorf("write stderr = %q, want empty", got)
	}
	out := e.mustRun("search", "sqlite")
	if !strings.HasPrefix(out, "mode: keyword\n") || !strings.Contains(out, "D-1  document  Migrations") {
		t.Errorf("output = %q", out)
	}
	out = e.mustRun("index")
	if want := "embeddings are off (embeddings.provider is none); keyword search needs no indexing\n"; out != want {
		t.Errorf("index output = %q, want %q", out, want)
	}
}

func TestSearchReportsQueuedAfterWrite(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newOllamaEnv(t, srv.URL)
	e.mustRun("doc", "create", "Migrations", "--kind", "note", "--body", "how the sqlite migrations run")
	e.process()

	srv.down.Store(true)
	out := e.mustRun("doc", "create", "Weather", "--kind", "note", "--body", "rain and sun")
	if !strings.Contains(out, "Weather") {
		t.Errorf("output = %q, want the document", out)
	}
	if got := e.stderr(); got != "" {
		t.Errorf("write stderr = %q, want empty", got)
	}
	var v service.DocumentView
	e.mustJSON(&v, "doc", "create", "Climate", "--kind", "note", "--body", "snow and wind")
	if v.ID != "D-3" {
		t.Errorf("view = %+v, want D-3", v)
	}

	srv.down.Store(false)
	var res service.SearchView
	e.mustJSON(&res, "search", "weather")
	if res.Pending == 0 || len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "index") {
		t.Errorf("search = %+v, want pending chunks and a warning", res)
	}
	if ids := hitIDs(res); slices.Contains(ids, "D-2") {
		t.Errorf("hits = %v, want the queued document not found yet", ids)
	}

	e.process()
	e.mustJSON(&res, "search", "weather")
	if res.Pending != 0 || len(res.Warnings) != 0 {
		t.Errorf("after a pass: search = %+v, want nothing pending", res)
	}
	if ids := hitIDs(res); !slices.Contains(ids, "D-2") {
		t.Errorf("hits = %v, want D-2", ids)
	}
}

func TestOpenAppDoesNotContactEmbedder(t *testing.T) {
	t.Parallel()
	live := newEmbedServer(t)
	e := newOllamaEnv(t, live.URL)
	e.mustRun("initiative", "list")
	if _, err := openApp(context.Background(), e.rt, globalFlags(t, e.rt)); err != nil {
		t.Fatal(err)
	}
	if got := live.requests.Load(); got != 0 {
		t.Errorf("requests = %d, want 0", got)
	}

	gone := newEmbedServer(t)
	gone.Close()
	e = newOllamaEnv(t, gone.URL)
	e.mustRun("initiative", "list")
	if got := gone.requests.Load(); got != 0 {
		t.Errorf("requests to the closed server = %d, want 0", got)
	}
}
