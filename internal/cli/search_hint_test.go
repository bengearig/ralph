package cli

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/embed"
)

const (
	ollamaHint = "; start Ollama, or set embeddings.provider to none for keyword-only search"
	vertexHint = "; check the Google credentials and the embeddings.vertex settings, or set embeddings.provider to none for keyword-only search"
)

func wantHint(t *testing.T, command string, err error, hint string) {
	t.Helper()
	if !errors.Is(err, embed.ErrUnavailable) || !strings.HasSuffix(err.Error(), hint) {
		t.Errorf("%s: err = %v, want ErrUnavailable ending in %q", command, err, hint)
	}
}

func TestSearchAndIndexHintForOllama(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newOllamaEnv(t, srv.URL)
	e.mustRun("doc", "create", "Migrations", "--kind", "note", "--body", "how the sqlite migrations run")
	e.process()
	srv.down.Store(true)
	e.mustRun("doc", "create", "Later", "--kind", "note", "--body", "not embedded yet")

	_, err := e.run("search", "migrations")
	wantHint(t, "search", err, ollamaHint)
	_, err = e.run("index")
	wantHint(t, "index", err, ollamaHint)
}

func TestSearchAndIndexHintForVertex(t *testing.T) {
	t.Parallel()
	srv := newVertexServer(t)
	e := newVertexEnv(t)
	failing := tokenProvider{err: errors.New("no token for you")}
	// The second command's automatic pass embeds what the first one queued.
	for _, args := range [][]string{{"doc", "create", "Migrations", "--kind", "note", "--body", "text"}, {"doc", "list"}} {
		if _, err := e.runVertex(srv, tokenProvider{}, args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if _, err := e.runVertex(srv, failing, "doc", "create", "Later", "--kind", "note", "--body", "not embedded yet"); err != nil {
		t.Fatal(err)
	}

	_, err := e.runVertex(srv, failing, "search", "migrations")
	wantHint(t, "search", err, vertexHint)
	_, err = e.runVertex(srv, failing, "index")
	wantHint(t, "index", err, vertexHint)
}

func TestSearchFromConnectedCloneHasNoHint(t *testing.T) {
	t.Parallel()
	e := newConnectEnv(t)
	target, err := url.Parse(e.url)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	const message = "embedding provider unavailable: the server's embedder is down"
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/search") {
			proxy.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":"unavailable","message":"` + message + `"}}`))
	}))
	t.Cleanup(front.Close)
	e.url = front.URL
	e.mustJoin()

	_, err = e.command("search", "migrations")
	if !errors.Is(err, embed.ErrUnavailable) || err.Error() != message {
		t.Errorf("search: err = %v, want only the server's message", err)
	}
	if _, err = e.command("index"); err == nil || strings.Contains(err.Error(), embeddingsProviderSetting) {
		t.Errorf("index: err = %v, want a refusal without a hint", err)
	}
}
