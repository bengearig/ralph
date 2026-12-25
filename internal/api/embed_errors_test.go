package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/mcpserver"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

func TestEmbeddingErrorsKeepOllamaDetailsFromClients(t *testing.T) {
	t.Parallel()
	const body = "s3cret-response-body"
	for name, tt := range map[string]struct {
		// status is what the stub answers with; 0 closes it instead.
		status        int
		public, local string
	}{
		"server error":  {http.StatusInternalServerError, "ollama: the server returned an error", body},
		"missing model": {http.StatusNotFound, `ollama model "nomic-embed-text" is not installed (run ` + "`ollama pull nomic-embed-text`)", body},
		"unreachable":   {0, "ollama: could not reach the server", "connection refused"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var status atomic.Int32
			ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if code := int(status.Load()); code != 0 {
					w.WriteHeader(code)
					_, _ = io.WriteString(w, `{"error":"`+body+` not found"}`)
					return
				}
				_, _ = io.WriteString(w, `{"embeddings":[[1,0]]}`)
			}))
			t.Cleanup(ollama.Close)
			loaded, err := config.Load(config.Sources{Environ: []string{
				"RALPH_EMBEDDINGS__PROVIDER=ollama", "RALPH_EMBEDDINGS__OLLAMA__BASE_URL=" + ollama.URL,
			}})
			if err != nil {
				t.Fatal(err)
			}
			var factory *appservice.Factory
			f := newMCPFixture(t, func(o *Options, st *sqlite.Store) {
				factory = appservice.NewFactory(st, loaded.Config, nil)
				o.Services = factory
			})
			_, key := f.member("alice", domain.RoleWrite, f.alpha)
			cs := f.connect("alpha", key, "")
			mustCallTool(t, cs, "initiative_create", map[string]any{"title": "Zebra", "brief": "Sell"})
			svc, err := factory.Service(f.alpha.ID, domain.Principal{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Reindex(t.Context(), false, nil); err != nil {
				t.Fatal(err)
			}
			if tt.status == 0 {
				ollama.Close()
			} else {
				status.Store(int32(tt.status))
			}
			private := []string{body, ollama.URL, strings.TrimPrefix(ollama.URL, "http://"), "dial tcp", "connection refused"}
			wantPrivate := func(where, got string) {
				t.Helper()
				for _, s := range private {
					if strings.Contains(got, s) {
						t.Errorf("%s holds %q: %s", where, s, got)
					}
				}
				if !strings.Contains(got, "embedding provider unavailable: ") {
					t.Errorf("%s does not say embedding is unavailable: %s", where, got)
				}
			}

			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
				f.http.URL+"/v1/projects/alpha/search?query=zebra", nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := (&http.Client{Transport: bearer(key)}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = res.Body.Close() }()
			got, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			wantPrivate("the API response", string(got))
			// JSON escapes the quotes of the model's name.
			want := strings.ReplaceAll(tt.public, `"`, `\"`)
			if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(got), want) {
				t.Errorf("API search = %d %s", res.StatusCode, got)
			}

			text, failed, err := callTool(t.Context(), cs, "search", map[string]any{"query": "zebra"})
			if err != nil || !failed {
				t.Fatalf("MCP search = %q, %v, %v", text, failed, err)
			}
			wantPrivate("the MCP result", text)
			if !strings.Contains(text, tt.public) || !strings.Contains(text, "(tell the user;") {
				t.Errorf("MCP search = %q", text)
			}

			log := f.log.String()
			for _, where := range []string{`"request_id"`, `"tool":"search"`} {
				found := false
				for line := range strings.Lines(log) {
					found = found || strings.Contains(line, `"request failed"`) && strings.Contains(line, where) &&
						strings.Contains(line, tt.local)
				}
				if !found {
					t.Errorf("no failure with %s and %q in the log:\n%s", where, tt.local, log)
				}
			}

			_, localErr := svc.Search(t.Context(), service.SearchInput{Query: "zebra"})
			if localErr == nil || !strings.Contains(localErr.Error(), tt.local) {
				t.Errorf("local search = %v, want %q", localErr, tt.local)
			}
			client, server := mcp.NewInMemoryTransports()
			if _, err := mcpserver.New(svc, "test", nil, mcpserver.Options{}).Connect(t.Context(), server, nil); err != nil {
				t.Fatal(err)
			}
			local, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(t.Context(), client, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = local.Close() })
			text, failed, err = callTool(t.Context(), local, "search", map[string]any{"query": "zebra"})
			if err != nil || !failed || !strings.Contains(text, tt.local) {
				t.Errorf("stdio search = %q, %v, %v, want %q", text, failed, err, tt.local)
			}
			if tt.status == http.StatusNotFound && !strings.Contains(text, "ollama pull nomic-embed-text") {
				t.Errorf("stdio search lacks the pull hint: %q", text)
			}
		})
	}
}
