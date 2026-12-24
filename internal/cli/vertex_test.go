package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"cloud.google.com/go/auth"

	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/embed/vertex"
	"github.com/bengearig/ralph/internal/service"
)

type tokenProvider struct{ err error }

func (p tokenProvider) Token(context.Context) (*auth.Token, error) {
	if p.err != nil {
		return nil, p.err
	}
	return &auth.Token{Value: "fake-token", Type: "Bearer"}, nil
}

// vertexServer answers embedContent with the fake embedder's vectors and records
// each request's task type.
type vertexServer struct {
	*httptest.Server
	mu        sync.Mutex
	taskTypes []string
}

func newVertexServer(t *testing.T) *vertexServer {
	t.Helper()
	s := &vertexServer{}
	fk := fake.New()
	fk.Dims = 768
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
			Config struct {
				TaskType string `json:"taskType"`
			} `json:"embedContentConfig"`
		}
		if !strings.HasSuffix(r.URL.Path, "/models/gemini-embedding-001:embedContent") ||
			json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Content.Parts) != 1 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.taskTypes = append(s.taskTypes, req.Config.TaskType)
		s.mu.Unlock()
		vecs, err := fk.Embed(r.Context(), embed.Document, []string{req.Content.Parts[0].Text})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"embedding": map[string]any{"values": vecs[0]}})
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *vertexServer) requested() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.taskTypes)
}

// runVertex runs a command whose Vertex embedder calls s with tokens from tokens.
func (e *planEnv) runVertex(s *vertexServer, tokens tokenProvider, args ...string) (string, error) {
	e.t.Helper()
	b := newBuilder(e.rt)
	b.vertexOptions = []vertex.Option{
		vertex.WithBaseURL(s.URL),
		vertex.WithCredentials(auth.NewCredentials(&auth.CredentialsOptions{TokenProvider: tokens})),
	}
	return e.runWith(b, args...)
}

func newVertexEnv(t *testing.T) *planEnv {
	t.Helper()
	return newProjectEnv(t, "embeddings:\n  provider: vertex\n  vertex:\n    project: test-project\n    location: us-central1\n")
}

func TestVertexWriteIsEmbeddedAndSearched(t *testing.T) {
	t.Parallel()
	srv := newVertexServer(t)
	e := newVertexEnv(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := e.runVertex(srv, tokenProvider{}, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}
	run("doc", "create", "Migrations", "--kind", "note", "--body", "how the sqlite migrations run")
	// The automatic pass of the next command embeds what the write queued.
	run("doc", "list")
	if got := srv.requested(); len(got) == 0 || slices.ContainsFunc(got, func(s string) bool { return s != "RETRIEVAL_DOCUMENT" }) {
		t.Fatalf("task types after the pass = %q, want documents", got)
	}
	if got := e.stderr(); got != "" {
		t.Errorf("stderr = %q, want empty", got)
	}

	var v service.SearchView
	if err := json.Unmarshal([]byte(run("search", "sqlite", "migrations", "--json")), &v); err != nil {
		t.Fatal(err)
	}
	if v.Mode != "vector" || v.Pending != 0 || !slices.Contains(hitIDs(v), "D-1") {
		t.Errorf("search = %+v, want D-1 in vector mode with nothing pending", v)
	}
	if got := srv.requested(); got[len(got)-1] != "RETRIEVAL_QUERY" {
		t.Errorf("task types = %q, want a query last", got)
	}
}

func TestVertexWriteSucceedsWithoutCredentials(t *testing.T) {
	t.Parallel()
	srv := newVertexServer(t)
	e := newVertexEnv(t)
	failing := tokenProvider{err: errors.New("no token for you")}
	for _, title := range []string{"Migrations", "Weather"} {
		out, err := e.runVertex(srv, failing, "doc", "create", title, "--kind", "note", "--body", "text")
		if err != nil || !strings.Contains(out, title) {
			t.Fatalf("write with failing credentials: %q, %v", out, err)
		}
	}
	// The second write's automatic pass tried to embed the first.
	if got := e.stderr(); !strings.Contains(got, "queued item(s) failed") {
		t.Errorf("stderr = %q, want the failed pass reported", got)
	}
	if _, err := e.runVertex(srv, failing, "index"); !errors.Is(err, embed.ErrUnavailable) {
		t.Errorf("index = %v, want embed.ErrUnavailable", err)
	}
	if got := srv.requested(); len(got) != 0 {
		t.Errorf("requests = %q, want none without a token", got)
	}
}
