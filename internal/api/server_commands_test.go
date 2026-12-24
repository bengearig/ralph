package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/api"
	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/cli"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/identity"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

func TestServerCommandsApplyToTheNextRequest(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := filepath.Join(dir, "server.db")
	run := serverCommands(t, dir, db)
	createKey := func() identity.NewKey {
		t.Helper()
		var k identity.NewKey
		if err := json.Unmarshal([]byte(run("key", "create", "alice", "--name", "k", "--json")), &k); err != nil {
			t.Fatal(err)
		}
		return k
	}

	run("principal", "add", "alice", "--admin")
	run("project", "create", "Alpha")
	key, other := createKey(), createKey()
	run("grant", "set", "alice", "alpha", "write")

	st, err := sqlite.Open(t.Context(), db, sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	loaded, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatal(err)
	}
	handler := api.NewWithProbeRoutes(api.Options{
		Identity: st, Projects: st, Services: appservice.NewFactory(st, loaded.Config, nil),
	})
	want := func(step, method string, k identity.NewKey, code int) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, "/v1/projects/alpha/probe", nil)
		req.Header.Set("Authorization", "Bearer "+k.Secret)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != code {
			t.Errorf("%s: %s = %d %s, want %d", step, method, w.Code, w.Body, code)
		}
	}

	want("granted write", http.MethodGet, key, http.StatusNoContent)
	want("granted write", http.MethodPost, key, http.StatusNoContent)

	run("grant", "set", "alice", "alpha", "read")
	want("changed to read", http.MethodGet, key, http.StatusNoContent)
	want("changed to read", http.MethodPost, key, http.StatusForbidden)

	run("key", "revoke", key.Prefix, "--yes")
	want("revoked", http.MethodGet, key, http.StatusUnauthorized)
	want("another key revoked", http.MethodGet, other, http.StatusNoContent)

	run("principal", "disable", "alice")
	want("disabled", http.MethodGet, other, http.StatusUnauthorized)
	run("principal", "enable", "alice")
	want("enabled", http.MethodGet, other, http.StatusNoContent)

	run("grant", "remove", "alice", "alpha", "--yes")
	want("grant removed", http.MethodGet, other, http.StatusNotFound)
}

// testRuntime is a runtime that reads nothing outside dir.
func testRuntime(dir string, out, errOut io.Writer) cli.Runtime {
	return cli.Runtime{
		In: strings.NewReader(""), Out: out, Err: errOut, WorkDir: dir,
		ConfigDir:    func() (string, error) { return dir, nil },
		StoreOptions: []sqlite.Option{sqlite.WithoutSync()},
	}
}

// databaseEnv is the environment variable that names the database at path.
func databaseEnv(path string) string {
	return config.EnvVar("storage.path") + "=" + path
}

// serverCommands runs "ralph server" commands on db and returns their output.
func serverCommands(t *testing.T, dir, db string) func(args ...string) string {
	return func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		rt := testRuntime(dir, &out, &errOut)
		rt.Environ = []string{databaseEnv(db)}
		if err := cli.Execute(t.Context(), rt, append([]string{"server"}, args...)); err != nil {
			t.Fatalf("server %v: %v\n%s", args, err, &errOut)
		}
		return out.String()
	}
}
