package cli

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
)

const (
	dbIndexQuery = `SELECT indexname FROM pg_indexes
		WHERE schemaname = 'ralph' AND tablename = 'chunks' AND indexdef LIKE '%USING hnsw%' ORDER BY 1`
	dbStateQuery = `SELECT nspname FROM pg_namespace WHERE nspname = 'ralph'
		UNION ALL SELECT extname FROM pg_extension WHERE extname = 'vector'`
)

type dbEnv struct {
	t   *testing.T
	rt  Runtime
	url string
	out func() string
}

// newDBEnv is a runtime outside any project, set up by the environment alone.
func newDBEnv(t *testing.T, url string) *dbEnv {
	t.Helper()
	rt, out, _ := testRuntime(t)
	rt.Environ = []string{
		config.EnvVar("storage.driver") + "=" + config.StorageDriverPostgres,
		"RALPH_POSTGRES_URL=" + url,
	}
	return &dbEnv{t: t, rt: rt, url: url, out: func() string {
		s := out.String()
		out.Reset()
		return s
	}}
}

func (e *dbEnv) run(args ...string) string {
	e.t.Helper()
	if err := Execute(context.Background(), e.rt, append([]string{"db", "migrate"}, args...)); err != nil {
		e.t.Fatalf("db migrate %v: %v", args, err)
	}
	return e.out()
}

func (e *dbEnv) json(args ...string) dbMigrateResult {
	e.t.Helper()
	text := e.run(append(args, "--json")...)
	for _, key := range []string{`"applied": null`, `"created": null`, `"dropped": null`} {
		if strings.Contains(text, key) {
			e.t.Errorf("output has %s: %s", key, text)
		}
	}
	var res dbMigrateResult
	if err := json.Unmarshal([]byte(text), &res); err != nil {
		e.t.Fatalf("invalid JSON %q: %v", text, err)
	}
	return res
}

func (e *dbEnv) dimensions(list string) {
	name := config.EnvVar("storage.postgres.vector_dimensions") + "="
	e.rt.Environ = append(slices.DeleteFunc(e.rt.Environ, func(v string) bool { return strings.HasPrefix(v, name) }), name+list)
}

func (e *dbEnv) indexes(want ...string) {
	e.t.Helper()
	if got := postgrestest.Strings(e.t, e.url, dbIndexQuery); !slices.Equal(got, want) {
		e.t.Errorf("indexes = %v, want %v", got, want)
	}
}

func checkChanges(t *testing.T, got dbMigrateResult, applied, created, dropped []string) {
	t.Helper()
	if !slices.Equal(got.Applied, applied) || !slices.Equal(got.Created, created) || !slices.Equal(got.Dropped, dropped) {
		t.Errorf("applied %v, created %v, dropped %v; want %v, %v, %v",
			got.Applied, got.Created, got.Dropped, applied, created, dropped)
	}
}

func TestDBMigrate(t *testing.T) {
	t.Parallel()
	e := newDBEnv(t, postgrestest.Database(t))
	const i3, i768 = "chunks_embedding_hnsw_3", "chunks_embedding_hnsw_768"

	planned := e.json("--dry-run")
	if !planned.DryRun || len(planned.Applied) == 0 {
		t.Fatalf("dry run of an empty database = %+v", planned)
	}
	checkChanges(t, planned, planned.Applied, []string{i768}, nil)
	if got := postgrestest.Strings(t, e.url, dbStateQuery); len(got) != 0 {
		t.Errorf("the dry run created %v", got)
	}
	if got, want := e.run("--dry-run"), "would apply migration "+planned.Applied[0]+"\n"; !strings.HasPrefix(got, want) ||
		!strings.Contains(got, "would create index "+i768+"\n") {
		t.Errorf("dry run text = %q", got)
	}

	first := e.json()
	if first.DryRun {
		t.Errorf("a real run reports a dry run")
	}
	checkChanges(t, first, planned.Applied, []string{i768}, nil)
	e.indexes(i768)

	checkChanges(t, e.json(), nil, nil, nil)
	if got := e.run(); got != "the database is up to date\n" {
		t.Errorf("second run = %q", got)
	}
	e.indexes(i768)

	// An index ralph did not name is not its to drop.
	postgrestest.Exec(t, e.url, `CREATE INDEX mine ON ralph.chunks USING hnsw ((embedding::public.vector(4)) public.vector_cosine_ops) WHERE dims = 4`)

	e.dimensions("768,3")
	checkChanges(t, e.json(), nil, []string{i3}, nil)
	e.indexes(i3, i768, "mine")

	e.dimensions("5")
	const i5 = "chunks_embedding_hnsw_5"
	checkChanges(t, e.json("--dry-run"), nil, []string{i5}, []string{i3, i768})
	e.indexes(i3, i768, "mine")
	if got, want := e.run("--dry-run"), "would drop index "+i3+"\nwould drop index "+i768+"\nwould create index "+i5+"\n"; got != want {
		t.Errorf("dry run text = %q, want %q", got, want)
	}
	if got, want := e.run(), "dropped index "+i3+"\ndropped index "+i768+"\ncreated index "+i5+"\n"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	e.indexes(i5, "mine")

	def := postgrestest.Strings(t, e.url, `SELECT indexdef FROM pg_indexes WHERE schemaname = 'ralph' AND indexname = '`+i5+`'`)
	for _, want := range []string{"vector(5)", "vector_cosine_ops", "WHERE (dims = 5)"} {
		if len(def) != 1 || !strings.Contains(def[0], want) {
			t.Errorf("index definition %q lacks %q", def, want)
		}
	}
}

func TestDBMigrateReadsTheProjectSettings(t *testing.T) {
	t.Parallel()
	e := newDBEnv(t, postgrestest.Database(t))
	e.rt.Environ = []string{"PLAN_URL=" + e.url}
	writeFile(t, config.ProjectPath(e.rt.WorkDir),
		"storage:\n  driver: postgres\n  postgres:\n    url_env: PLAN_URL\n    vector_dimensions: [7]\n")
	e.rt.WorkDir = filepath.Join(e.rt.WorkDir, "sub")
	if err := os.Mkdir(e.rt.WorkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.run()
	e.indexes("chunks_embedding_hnsw_7")
	if got := postgrestest.Strings(t, e.url, `SELECT slug FROM ralph.projects`); len(got) != 0 {
		t.Errorf("db migrate created the projects %v", got)
	}
}

func TestDBMigrateWithoutThePermissionForTheExtension(t *testing.T) {
	t.Parallel()
	server := postgrestest.URL(t)
	role := postgrestest.Name("ralph_test_role_")
	const password = "hunter2secret"
	postgrestest.Exec(t, server, `CREATE ROLE `+role+` LOGIN PASSWORD '`+password+`'`)
	// Registered first, so that it runs after the database holding the grant is gone.
	t.Cleanup(func() { postgrestest.Exec(t, server, `DROP ROLE `+role) })
	admin := postgrestest.Database(t)
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	postgrestest.Exec(t, server, `GRANT CREATE ON DATABASE `+strings.TrimPrefix(u.Path, "/")+` TO `+role)
	u.User = url.UserPassword(role, password)
	e := newDBEnv(t, u.String())

	err = Execute(context.Background(), e.rt, []string{"db", "migrate"})
	if err == nil || !strings.Contains(err.Error(), "ask the database administrator to run CREATE EXTENSION vector in this database") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), password) {
		t.Errorf("error holds the password: %v", err)
	}
	if got := e.out(); got != "" {
		t.Errorf("output = %q", got)
	}
	if got := postgrestest.Strings(t, admin, dbStateQuery); len(got) != 0 {
		t.Errorf("the failed run left %v", got)
	}
}

func TestDBMigrateRefused(t *testing.T) {
	t.Parallel()
	const password = "hunter2secret"
	postgresDriver := config.EnvVar("storage.driver") + "=postgres"
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	for _, tc := range []struct {
		name    string
		project bool
		environ []string
		want    string
	}{
		{"sqlite outside a project", false, nil, "a SQLite database upgrades itself"},
		{"sqlite project", true, nil, "needs storage.driver postgres"},
		{"no URL", false, []string{postgresDriver}, "set the environment variable RALPH_POSTGRES_URL"},
		{"no server", false, []string{postgresDriver, "RALPH_POSTGRES_URL=postgres://ralph:" + password + "@" + l.Addr().String() + "/plan?sslmode=disable"},
			"the PostgreSQL connection failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt, out, errOut := testRuntime(t)
			rt.Environ = tc.environ
			if tc.project {
				writeFile(t, config.ProjectPath(rt.WorkDir), "storage:\n  driver: sqlite\n")
			}
			for _, args := range [][]string{{"db", "migrate"}, {"db", "migrate", "--dry-run"}} {
				err := Execute(context.Background(), rt, args)
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("%v: err = %v, want %q", args, err, tc.want)
				}
				for _, text := range []string{err.Error(), out.String(), errOut.String()} {
					if strings.Contains(text, password) {
						t.Errorf("%v: %q holds the password", args, text)
					}
				}
			}
			if out.Len() != 0 {
				t.Errorf("output = %q", out.String())
			}
			if tc.project {
				dir := filepath.Join(rt.WorkDir, names.ProjectDir)
				if got := dirNames(t, dir); !slices.Equal(got, []string{filepath.Base(config.ProjectPath(rt.WorkDir))}) {
					t.Errorf("%s holds %v", names.ProjectDir, got)
				}
			}
		})
	}
}
