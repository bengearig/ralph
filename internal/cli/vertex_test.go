package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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

// vertexServer answers embedContent with the fake embedder's vectors, or refuses
// once deny is called, and records each request's task type.
type vertexServer struct {
	*httptest.Server
	mu        sync.Mutex
	taskTypes []string
	denial    string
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
		denial := s.denial
		s.mu.Unlock()
		if denial != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
				"code": http.StatusForbidden, "message": denial, "status": "PERMISSION_DENIED",
			}})
			return
		}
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

// deny answers every later request with 403 and message.
func (s *vertexServer) deny(message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.denial = message
}

// options point an embedder at s with tokens from tokens.
func (s *vertexServer) options(tokens tokenProvider) []vertex.Option {
	return []vertex.Option{
		vertex.WithBaseURL(s.URL),
		vertex.WithCredentials(auth.NewCredentials(&auth.CredentialsOptions{TokenProvider: tokens})),
	}
}

// runVertex runs a command whose Vertex embedder calls s with tokens from tokens.
func (e *planEnv) runVertex(s *vertexServer, tokens tokenProvider, args ...string) (string, error) {
	e.t.Helper()
	b := newBuilder(e.rt)
	b.vertexOptions = s.options(tokens)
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

// awaitIndexFailure waits until the index status reports a failure to index the
// resource with the ID, and returns that answer.
func (h *hosted) awaitIndexFailure(slug, id string) string {
	h.t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(waitLimit)
	for {
		got := get(h.serve.address, "/v1/projects/"+slug+"/index", h.key)
		var v service.IndexStatusView
		if got.err != nil || got.status != http.StatusOK || json.Unmarshal([]byte(got.body), &v) != nil {
			h.t.Fatalf("index status = %+v", got)
		}
		if slices.ContainsFunc(v.Failed, func(f service.IndexFailureView) bool { return f.ID == id }) {
			return got.body
		}
		select {
		case <-tick.C:
		case <-deadline:
			h.t.Fatalf("no failure to index %s, the last answer %s:\n%s", id, got.body, h.serve.log)
		}
	}
}

func TestServeVertexEmbedsAndSearches(t *testing.T) {
	t.Parallel()
	const (
		text    = "Herons nest above the weir."
		project = "projects/hidden-project"
		account = "hidden-account@hidden-project.iam.gserviceaccount.com"
		denial  = "Permission denied on " + project + " for " + account
		short   = "embedding provider unavailable: vertex: Google denied access"
	)
	srv := newVertexServer(t)
	h := newHosted(t)
	h.rt.Environ = []string{
		"RALPH_EMBEDDINGS__PROVIDER=vertex",
		"RALPH_EMBEDDINGS__VERTEX__PROJECT=test-project",
		"RALPH_EMBEDDINGS__VERTEX__LOCATION=us-central1",
	}
	h.project("alpha")
	h.start(func(b *builder) { b.vertexOptions = srv.options(tokenProvider{}) })

	document := h.created("alpha", "/documents", map[string]any{"kind": "design", "title": "Weir", "body": text})
	h.awaitFound("alpha", text, document)
	for _, want := range []string{"RETRIEVAL_DOCUMENT", "RETRIEVAL_QUERY"} {
		if got := srv.requested(); !slices.Contains(got, want) {
			t.Errorf("task types = %q, want %s among them", got, want)
		}
	}

	srv.deny(denial)
	// Left unembedded, so that the index status has a failure to report.
	refused := h.created("alpha", "/documents", map[string]any{"kind": "design", "title": "Ford", "body": "Otters."})
	status := h.awaitIndexFailure("alpha", refused)
	search := get(h.serve.address, "/v1/projects/alpha/search?query="+url.QueryEscape(text), h.key)
	if search.err != nil || search.status != http.StatusServiceUnavailable {
		t.Errorf("search = %+v, want 503", search)
	}
	for name, body := range map[string]string{"search": search.body, "index status": status} {
		if !strings.Contains(body, short) || !strings.Contains(body, "the log has the details") {
			t.Errorf("%s = %s, want the short message", name, body)
		}
		for _, secret := range []string{"hidden-project", "hidden-account"} {
			if strings.Contains(body, secret) {
				t.Errorf("%s = %s, names %s", name, body, secret)
			}
		}
	}
	h.awaitLog("embedding with Vertex AI failed", project, account)
	h.stop()
}
