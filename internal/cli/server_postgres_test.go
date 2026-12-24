package cli

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
	"github.com/bengearig/ralph/internal/taskmanager"
	faketasks "github.com/bengearig/ralph/internal/taskmanager/fake"
)

// newPostgresServerEnv runs server commands against the database at url, with
// no storage.path.
func newPostgresServerEnv(t *testing.T, url string) *serverEnv {
	t.Helper()
	e := newServerEnv(t)
	e.db = ""
	e.rt.Environ = []string{config.EnvVar("storage.driver") + "=postgres", "RALPH_POSTGRES_URL=" + url}
	return e
}

// serverRefused runs serve and server commands, each of which must fail with
// want and without naming the connection URL or its password.
func (e *serverEnv) serverRefused(url, want string) {
	e.t.Helper()
	for _, args := range [][]string{{"principal", "add", "alice"}, {"project", "list"}, {"reindex", "--all"}} {
		err := e.run(args...)
		assertExitOne(e.t, err)
		if err == nil || !strings.Contains(err.Error(), want) {
			e.t.Errorf("server %v: err = %v, want %q", args, err, want)
			continue
		}
		noSecrets(e.t, url, err.Error(), e.out, e.errOut)
	}
	rt, out, errOut := testRuntime(e.t)
	rt.Environ = e.rt.Environ
	err := runServe(e.t, rt, "--listen", "127.0.0.1:0")
	assertExitOne(e.t, err)
	if err == nil || !strings.Contains(err.Error(), want) {
		e.t.Errorf("serve: err = %v, want %q", err, want)
		return
	}
	noSecrets(e.t, url, err.Error(), out.String(), errOut.String())
}

func (e *serverEnv) migrate() {
	e.t.Helper()
	rt, _, _ := testRuntime(e.t)
	rt.Environ = e.rt.Environ
	if err := Execute(e.t.Context(), rt, []string{"db", "migrate"}); err != nil {
		e.t.Fatal(err)
	}
}

func TestPostgresServer(t *testing.T) {
	t.Parallel()
	const text = "Herons nest above the weir."
	db := postgrestest.Database(t)
	e := newPostgresServerEnv(t, db)
	e.rt.Environ = append(e.rt.Environ,
		"RALPH_EMBEDDINGS__PROVIDER=ollama",
		"RALPH_EMBEDDINGS__OLLAMA__BASE_URL="+newFakeOllama(t).URL,
		"RALPH_TASK_MANAGER__PROVIDER=jira",
		"RALPH_TASK_MANAGER__JIRA__BASE_URL=https://example.atlassian.net",
		"RALPH_TASK_MANAGER__JIRA__PROJECT_KEY=PROJ",
		"RALPH_TASK_MANAGER__JIRA__CANCELED_STATUS=Cancelled",
	)
	// A Postgres store has no file, so no file system is looked at.
	e.rt.DetectFileSystem = detectNFS
	objects := func() []string {
		return postgrestest.Strings(t, db, `SELECT 'schema ' || nspname FROM pg_namespace
			UNION ALL SELECT 'extension ' || extname FROM pg_extension ORDER BY 1`)
	}

	before := objects()
	e.serverRefused(db, "ralph db migrate")
	if after := objects(); !slices.Equal(after, before) {
		t.Errorf("an unmigrated database changed from %q to %q", before, after)
	}
	e.migrate()

	h := &hosted{serverEnv: e}
	e.mustRun("principal", "add", "root", "--admin")
	h.key = e.createKey("root").Secret
	h.project("alpha")
	e.mustRun("reindex", "alpha")

	// Neither setting is of any use to a server.
	unused := filepath.Join(t.TempDir(), "unused.db")
	e.db = unused
	e.rt.Environ = append(e.rt.Environ, config.EnvVar("storage.postgres.project")+"=nosuch", "HOOK_SECRET=s3cret")

	calls := make(chan []byte, 16)
	receiver := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("webhook body: %v", err)
		}
		calls <- body
	}))
	t.Cleanup(receiver.Close)

	c := &cardHost{hosted: h, provider: faketasks.New()}
	c.use = c.provider
	c.serveCards(nil)
	if h.serve.driver != "postgres" || h.serve.database != "" {
		t.Errorf("logged driver %q and database %q, want the driver alone", h.serve.driver, h.serve.database)
	}
	if got := getHealth(h.serve.address); got.err != nil || got.status != http.StatusOK || got.body != `{"status":"ok"}` {
		t.Errorf("health = %+v, want 200", got)
	}
	if got := postgrestest.Strings(t, db, `SELECT key FROM ralph.store_meta WHERE key = 'store_id'`); len(got) != 1 {
		t.Errorf("store identifiers = %q, want one", got)
	}

	h.webhook("alpha", "hook", receiver.URL)
	initiative := h.created("alpha", "/initiatives", map[string]any{"title": "River"})
	got := get(h.serve.address, "/v1/projects/alpha/initiatives/"+initiative, h.key)
	if got.err != nil || got.status != http.StatusOK || !strings.Contains(got.body, `"title":"River"`) {
		t.Errorf("GET %s = %+v", initiative, got)
	}
	select {
	case body := <-calls:
		if !strings.Contains(string(body), "initiative.created") {
			t.Errorf("delivered %s", body)
		}
	case <-time.After(waitLimit):
		t.Fatalf("no delivery:\n%s", h.serve.log)
	}
	document := h.created("alpha", "/documents", map[string]any{"kind": "design", "title": "Weir", "body": text})
	h.awaitFound("alpha", text, document)
	if j := c.await(c.queue("sync", "{}")); j.State != string(taskmanager.JobDone) {
		t.Errorf("card job = %+v, want it done", j)
	}
	e.mustRun("reindex", "--all")
	h.stop()
	noSecrets(t, db, h.serve.log.String())
	if _, err := os.Stat(unused); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("storage.path: %v, want no file there", err)
	}

	e.rt.PostgresOptions = []postgres.Option{postgres.WithLockTimeout(50 * time.Millisecond)}
	c.serveCards(nil)
	writer, err := postgres.Open(t.Context(), db, postgres.WithMaxConns(postgrestest.MaxConns))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	err = writer.InTx(t.Context(), func(store.Store) error {
		err := e.run("project", "create", "beta")
		assertExitOne(t, err)
		if !errors.Is(err, store.ErrBusy) || e.out != "" {
			t.Errorf("project create: %q, %v; want the database reported busy", e.out, err)
		}
		res := postInitiative(t, h)
		if res.status != http.StatusServiceUnavailable || !strings.Contains(res.body, `"busy"`) {
			t.Errorf("create while another process writes = %+v, want 503 busy", res)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h.stop()
	e.rt.PostgresOptions = nil

	wrong, err := url.Parse(db)
	if err != nil {
		t.Fatal("the server URL could not be parsed")
	}
	wrong.User = url.UserPassword(wrong.User.Username(), "hunter2secret")
	newPostgresServerEnv(t, wrong.String()).serverRefused(wrong.String(), "password authentication failed")

	postgrestest.Exec(t, db, `INSERT INTO ralph.schema_migrations (version, name, applied_at) VALUES (9999, 'later', '')`)
	newPostgresServerEnv(t, db).serverRefused(db, "newer than this build")
	postgrestest.Exec(t, db, `DELETE FROM ralph.schema_migrations`)
	newPostgresServerEnv(t, db).serverRefused(db, "ralph db migrate")
}

func postInitiative(t *testing.T, h *hosted) response {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://"+h.serve.address+"/v1/projects/alpha/initiatives", strings.NewReader(`{"title":"Lost"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+h.key)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	if err := errors.Join(err, res.Body.Close()); err != nil {
		t.Fatal(err)
	}
	return response{status: res.StatusCode, body: string(body)}
}

func TestPostgresServerUnusable(t *testing.T) {
	t.Parallel()
	const password = "hunter2secret"
	// A port nothing listens on.
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, url, want string }{
		{"no server", "postgres://ralph:" + password + "@" + address + "/plan?sslmode=disable", "the PostgreSQL connection failed"},
		{"bad URL", "postgres://ralph:" + password + "@" + address + "/plan?sslmode=nonsense", "could not be parsed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newPostgresServerEnv(t, tc.url)
			e.serverRefused(tc.url, tc.want)
			assertEmptyDir(t, e.rt.WorkDir)
		})
	}
	t.Run("unset variable", func(t *testing.T) {
		t.Parallel()
		e := newPostgresServerEnv(t, "")
		e.serverRefused("postgres://unused", "set the environment variable RALPH_POSTGRES_URL")
		assertEmptyDir(t, e.rt.WorkDir)
	})
}
