package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
)

// localServices stands in for Ollama and for a webhook receiver.
type localServices struct {
	*httptest.Server
	hooks atomic.Int32
}

func newLocalServices(t *testing.T) *localServices {
	t.Helper()
	s := &localServices{}
	// A length that db migrate indexes by default, so search uses the index.
	embedder := &fake.Embedder{Dims: 768, Name: "fake/bow"}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hook", func(http.ResponseWriter, *http.Request) { s.hooks.Add(1) })
	mux.HandleFunc("POST /api/embed", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		vectors, err := embedder.Embed(r.Context(), embed.Document, req.Input)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": vectors})
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// withEnv returns the project with more environment variables.
func (p *e2eProject) withEnv(entries ...string) *e2eProject {
	c := *p
	c.env = append(slices.Clone(p.env), entries...)
	return &c
}

func (p *e2eProject) decode(v any, args ...string) {
	p.t.Helper()
	out := p.ralph(0, append(args, "--json")...)
	if err := json.Unmarshal([]byte(out), v); err != nil {
		p.t.Fatalf("%v: invalid JSON %q: %v", args, out, err)
	}
}

type searchReport struct {
	Mode    string `json:"mode"`
	Pending int    `json:"pending"`
	Hits    []struct {
		ID string `json:"id"`
	} `json:"hits"`
}

func (p *e2eProject) wantTopHit(mode, query, id string) {
	p.t.Helper()
	var r searchReport
	p.decode(&r, "search", query)
	if r.Mode != mode || r.Pending != 0 || len(r.Hits) == 0 || r.Hits[0].ID != id {
		p.t.Errorf("search %q = %+v, want a %s search with %s first and nothing pending", query, r, mode, id)
	}
}

type indexReport struct {
	Rechunked int    `json:"rechunked"`
	Embedded  int    `json:"embedded"`
	Remaining int    `json:"remaining"`
	Mode      string `json:"mode"`
}

func (p *e2eProject) rebuildIndex() indexReport {
	p.t.Helper()
	var r indexReport
	p.decode(&r, "index", "--rebuild")
	if r.Mode != "vector" || r.Rechunked == 0 || r.Remaining != 0 {
		p.t.Fatalf("index --rebuild = %+v, want every chunk embedded", r)
	}
	return r
}

// snapshot is the output of the commands that read the plan, by command line.
func (p *e2eProject) snapshot() map[string]string {
	p.t.Helper()
	commands := [][]string{
		{"status"}, {"status", "--archived"},
		{"initiative", "list", "--archived"}, {"milestone", "list"}, {"task", "list"}, {"doc", "list", "--archived"},
		{"webhook", "list"},
	}
	for _, id := range []string{"I-1", "I-2", "I-3"} {
		commands = append(commands, []string{"initiative", "show", id})
	}
	for _, id := range []string{"M-1", "M-2", "M-3"} {
		commands = append(commands, []string{"milestone", "show", id})
	}
	for _, id := range []string{"T-1", "T-2", "T-3", "T-4"} {
		commands = append(commands, []string{"task", "show", id})
	}
	for _, id := range []string{"D-1", "D-2", "D-3"} {
		commands = append(commands, []string{"doc", "show", id})
	}
	out := map[string]string{}
	for _, args := range commands {
		out[strings.Join(args, " ")] = p.ralph(0, append(args, "--json")...)
	}
	return out
}

func TestMoveToPostgresEndToEnd(t *testing.T) {
	t.Parallel()
	database := postgrestest.Database(t)
	services := newLocalServices(t)
	p := newE2EProject(t).withEnv(
		"RALPH_POSTGRES_URL="+database,
		"HOOK_SECRET=secret",
		config.EnvVar("embeddings.provider")+"=ollama",
		config.EnvVar("embeddings.ollama.base_url")+"="+services.URL,
	)

	for _, args := range [][]string{
		{"webhook", "add", "hook", services.URL + "/hook", "--secret-env", "HOOK_SECRET"},
		{"initiative", "create", "Move the plan", "--brief", "Keep the plan in a shared database."},
		{"initiative", "create", "Follow up"},
		{"initiative", "create", "Shelved"},
		{"milestone", "create", "I-1", "Copy", "--description", "Copy every row."},
		{"milestone", "create", "I-1", "Verify", "--depends-on", "M-1"},
		{"milestone", "create", "I-2", "Tidy", "--depends-on", "M-2"},
		{"doc", "create", "Locking", "--kind", "decision", "--initiative", "I-1",
			"--body", "Writers queue on an advisory lock."},
		{"doc", "create", "Glossary", "--kind", "reference", "--body", "Words the project uses."},
		{"doc", "create", "Old idea", "--kind", "note", "--initiative", "I-3", "--body", "Replicate files."},
		{"task", "create", "M-1", "Read the source", "--description", "Read it.", "--criteria", "It is read."},
		{"task", "create", "M-2", "Compare", "--description", "Compare them.", "--criteria", "They match."},
		{"task", "create", "M-3", "Remove leftovers"},
		{"task", "quick", "Fix login bug", "--description", "Fix it.", "--criteria", "Login works."},
		{"task", "status", "T-1", "TODO"},
		{"task", "status", "T-2", "TODO"},
		{"task", "note", "T-1", "Start with the projects."},
		{"task", "note", "T-3", "Needs detail.", "--kind", "KICKBACK"},
		{"initiative", "archive", "I-3", "--promote", "none"},
		// Leaves git records behind for the copy to carry.
		{"loop", "--milestone", "M-1"},
	} {
		p.ralph(0, args...)
	}
	p.merge("M-1")

	built := p.rebuildIndex()
	const query = "advisory lock writers queue"
	p.wantTopHit("vector", query, "D-1")
	before := p.snapshot()
	if !strings.Contains(before["task show T-1"], "Start with the projects.") ||
		!strings.Contains(before["milestone show M-1"], `"head_commit"`) {
		t.Fatalf("the source lacks a note or a git record:\n%s\n%s", before["task show T-1"], before["milestone show M-1"])
	}

	onPostgres := p.withEnv(config.EnvVar("storage.driver") + "=postgres")
	onPostgres.ralph(0, "db", "migrate")
	var copied struct {
		Projects []struct {
			Slug string `json:"slug"`
		} `json:"projects"`
	}
	p.decode(&copied, "db", "copy")
	if len(copied.Projects) != 1 {
		t.Fatalf("copied projects = %+v, want one", copied.Projects)
	}

	configPath := config.ProjectPath(p.dir)
	settings, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	settings = append(settings, "\nstorage:\n  driver: postgres\n  postgres:\n    project: "+copied.Projects[0].Slug+"\n"...)
	if err := os.WriteFile(configPath, settings, 0o644); err != nil {
		t.Fatal(err)
	}
	// Out of the way, so that nothing below can read the old database.
	sqliteFile := filepath.Join(p.dir, names.ProjectDir, "ralph.db")
	if err := os.Rename(sqliteFile, sqliteFile+".moved"); err != nil {
		t.Fatal(err)
	}

	after := p.snapshot()
	for command, want := range before {
		if got := after[command]; got != want {
			t.Errorf("%s differs:\nsqlite:   %s\npostgres: %s", command, want, got)
		}
	}

	var unindexed searchReport
	p.decode(&unindexed, "search", query)
	if len(unindexed.Hits) != 0 {
		t.Errorf("search before the rebuild = %+v, want no hits", unindexed)
	}
	// SQLite kept its embeddings through the rebuild; the copy has none.
	if rebuilt := p.rebuildIndex(); rebuilt.Rechunked != built.Rechunked || rebuilt.Embedded < rebuilt.Rechunked {
		t.Errorf("index --rebuild = %+v, want %d owners rechunked and every chunk embedded", rebuilt, built.Rechunked)
	}
	p.wantTopHit("vector", query, "D-1")
	p.withEnv(config.EnvVar("embeddings.provider")+"=none").wantTopHit("keyword", query, "D-1")

	delivered := services.hooks.Load()
	var created struct {
		ID string `json:"id"`
	}
	p.decode(&created, "task", "create", "M-2", "Report", "--description", "Report it.", "--criteria", "It is listed.")
	if created.ID != "T-5" {
		t.Errorf("task created after the copy = %s, want T-5", created.ID)
	}
	p.ralph(0, "process", "--once")
	if got := services.hooks.Load(); got <= delivered {
		t.Errorf("webhook deliveries = %d, want more than %d", got, delivered)
	}

	p.ralph(0, "task", "status", created.ID, "TODO")
	p.ralph(0, "loop", "--milestone", "M-2")
	for _, id := range []string{"T-2", created.ID} {
		if got := p.taskStatus(id); got != "DONE" {
			t.Errorf("%s = %s after the loop on postgres, want DONE", id, got)
		}
	}
	if _, err := os.Stat(sqliteFile); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s: %v, want no SQLite database after the move", sqliteFile, err)
	}
}
