package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/store/storetest"
)

// newCopyEnv is a SQLite project with a plan, and a settings variable naming
// the database at url.
func newCopyEnv(t *testing.T, url string) *planEnv {
	t.Helper()
	e := newPlanEnv(t)
	e.rt.Environ = []string{"RALPH_POSTGRES_URL=" + url, config.EnvVar("embeddings.provider") + "=none"}
	for _, args := range [][]string{
		{"initiative", "create", "Ship it", "--brief", "the brief"},
		{"milestone", "create", "I-1", "First milestone"},
		{"milestone", "create", "I-1", "Second milestone", "--depends-on", "M-1"},
		{"task", "create", "M-1", "First task", "--description", "d", "--criteria", "c"},
		{"task", "create", "M-2", "Second task"},
		{"task", "note", "T-1", "a note"},
		{"doc", "create", "Design", "--kind", "design", "--initiative", "I-1", "--body", "b"},
		{"webhook", "add", "hook", "https://example.test/hook", "--secret-env", "HOOK_SECRET"},
	} {
		e.mustRun(args...)
	}
	return e
}

func copyState(e *planEnv) string {
	e.t.Helper()
	return targetState(e) + e.mustRun("task", "show", "T-1", "--json") + e.mustRun("webhook", "list", "--json")
}

func migrateTarget(e *planEnv) {
	e.t.Helper()
	was := e.rt.Environ
	e.rt.Environ = append(slices.Clone(was), config.EnvVar("storage.driver")+"=postgres")
	e.mustRun("db", "migrate")
	e.rt.Environ = was
}

// databaseState is every row of the copied tables of the database at url.
func databaseState(t *testing.T, url string) []string {
	t.Helper()
	queries := make([]string, len(store.CopiedTables))
	for i, table := range store.CopiedTables {
		queries[i] = `SELECT '` + table + ` ' || row_to_json(r)::text FROM ralph.` + table + ` r`
	}
	return postgrestest.Strings(t, url, strings.Join(queries, " UNION ALL ")+" ORDER BY 1")
}

// copyRefused runs db copy and db copy --dry-run, which must fail with every
// one of want and leave the target unchanged.
func copyRefused(e *planEnv, url string, is error, want ...string) {
	e.t.Helper()
	before := databaseState(e.t, url)
	for _, args := range [][]string{{"db", "copy"}, {"db", "copy", "--dry-run"}} {
		_, err := e.run(args...)
		assertExitOne(e.t, err)
		e.refused(url, args, is, want...)
		if e.out.Len() != 0 {
			e.t.Errorf("%v: output = %q", args, e.out.String())
		}
	}
	if after := databaseState(e.t, url); !slices.Equal(after, before) {
		e.t.Errorf("the target changed:\nbefore %q\nafter  %q", before, after)
	}
}

func lockMissing(t *testing.T, e *planEnv) {
	t.Helper()
	path := config.LoopLockPath(e.rt.WorkDir, &config.Config{})
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s: %v, want no lock file", path, err)
	}
}

func TestDBCopy(t *testing.T) {
	t.Parallel()
	db := postgrestest.Database(t)
	e := newCopyEnv(t, db)
	migrateTarget(e)
	source := copyState(e)
	if !strings.Contains(source, "a note") {
		t.Fatalf("the source has no note: %s", source)
	}
	empty := databaseState(t, db)

	out := e.mustRun("db", "copy", "--dry-run")
	for _, want := range []string{"dry run: nothing was written", "project: ", "tasks", "left behind: events",
		"unfinished card jobs left behind: 0"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "next:") {
		t.Errorf("a dry run names next steps:\n%s", out)
	}
	noSecrets(t, db, out, e.errOut.String())
	if after := databaseState(t, db); !slices.Equal(after, empty) {
		t.Errorf("the dry run wrote %q", after)
	}
	lockMissing(t, e)

	var res dbCopyResult
	e.mustJSON(&res, "db", "copy")
	noSecrets(t, db, e.out.String(), e.errOut.String())
	if res.DryRun || len(res.Projects) != 1 || len(res.Differences) != 0 {
		t.Fatalf("report = %+v", res)
	}
	slug := res.Projects[0].Slug
	for _, want := range []store.TableCount{{Table: "projects", Rows: 1}, {Table: "milestones", Rows: 2},
		{Table: "milestone_dependencies", Rows: 1}, {Table: "tasks", Rows: 2}, {Table: "documents", Rows: 1}} {
		if !slices.Contains(res.Counts, want) {
			t.Errorf("counts %v lack %v", res.Counts, want)
		}
	}
	wantSteps := []string{"set storage.driver to postgres", "set storage.postgres.project to " + slug}
	if len(res.NextSteps) != 3 || !slices.Equal(res.NextSteps[:2], wantSteps) ||
		!strings.Contains(res.NextSteps[2], "ralph index --rebuild") {
		t.Errorf("next steps = %q", res.NextSteps)
	}
	if after := copyState(e); after != source {
		t.Errorf("the source changed:\nbefore %s\nafter  %s", source, after)
	}

	sqliteEnviron := e.rt.Environ
	e.rt.Environ = append(slices.Clone(sqliteEnviron), config.EnvVar("storage.driver")+"=postgres",
		config.EnvVar("storage.postgres.project")+"="+slug)
	if got := copyState(e); got != source {
		t.Errorf("the plan on postgres differs:\nsqlite   %s\npostgres %s", source, got)
	}
	if got := e.mustRun("task", "create", "M-1", "Third task"); !strings.Contains(got, "T-3") {
		t.Errorf("task created after the copy = %q, want T-3", got)
	}

	// The source is SQLite whatever the driver says, and the target now holds it.
	copyRefused(e, db, store.ErrConflict, "target already holds", "1 row of projects")
}

func TestDBCopyServerDatabase(t *testing.T) {
	t.Parallel()
	db := postgrestest.Database(t)
	path := filepath.Join(t.TempDir(), "server.db")
	source, err := sqlite.Open(t.Context(), path, sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	storetest.Populate(t, source)
	want, err := store.ReadDatabase(t.Context(), source)
	if err := errors.Join(err, source.Close()); err != nil {
		t.Fatal(err)
	}

	rt, out, errOut := testRuntime(t)
	rt.Environ = []string{"RALPH_POSTGRES_URL=" + db, config.EnvVar("storage.path") + "=" + path}
	e := &planEnv{t: t, rt: rt, out: out, errOut: errOut}
	migrateTarget(e)

	text := e.mustRun("db", "copy")
	for _, w := range []string{"source: " + path + "\n", "project: " + want.Projects[0].Slug, "project: " + want.Projects[1].Slug,
		"unfinished card jobs left behind: 2\n", "in each checkout", "ralph server reindex --all"} {
		if !strings.Contains(text, w) {
			t.Errorf("report lacks %q:\n%s", w, text)
		}
	}
	noSecrets(t, db, text, errOut.String())
	if n := len(databaseState(t, db)); n == 0 {
		t.Error("nothing was copied")
	}
}

func TestDBCopyRefused(t *testing.T) {
	t.Parallel()

	t.Run("unmigrated target", func(t *testing.T) {
		t.Parallel()
		db := postgrestest.Database(t)
		e := newCopyEnv(t, db)
		for _, args := range [][]string{{"db", "copy"}, {"db", "copy", "--dry-run"}} {
			e.refused(db, args, nil, "ralph db migrate")
		}
		if got := postgrestest.Strings(t, db, dbStateQuery); len(got) != 0 {
			t.Errorf("the refused copy created %v", got)
		}
	})

	t.Run("non-empty target", func(t *testing.T) {
		t.Parallel()
		db := postgrestest.Database(t)
		e := newCopyEnv(t, db)
		migrateTarget(e)
		postgrestest.Exec(t, db, `INSERT INTO ralph.principals (name, kind, is_admin, created_at)
			VALUES ('root', 'user', true, '2026-01-02T03:04:05Z')`)
		copyRefused(e, db, store.ErrConflict, "target already holds 1 row of principals")
	})

	t.Run("loop running", func(t *testing.T) {
		t.Parallel()
		db := postgrestest.Database(t)
		e := newCopyEnv(t, db)
		migrateTarget(e)
		lock, err := looplock.Acquire(config.LoopLockPath(e.rt.WorkDir, &config.Config{}), "milestone M-1")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lock.Release() })
		copyRefused(e, db, looplock.ErrLoopRunning, "cannot copy the database")
	})

	t.Run("text Postgres cannot hold", func(t *testing.T) {
		t.Parallel()
		db := postgrestest.Database(t)
		e := newCopyEnv(t, db)
		migrateTarget(e)
		execSource(t, filepath.Join(e.rt.WorkDir, ".ralph", "ralph.db"), "UPDATE tasks SET title = 'a' || char(0) WHERE id = 2")
		copyRefused(e, db, domain.ErrInvalid, "restoring task 2")
	})

	t.Run("verification failure", func(t *testing.T) {
		t.Parallel()
		db := postgrestest.Database(t)
		e := newCopyEnv(t, db)
		migrateTarget(e)
		postgrestest.Exec(t, db, `CREATE FUNCTION ralph.spoil() RETURNS trigger LANGUAGE plpgsql
			AS $$ BEGIN NEW.title := NEW.title || ' spoiled'; RETURN NEW; END $$`)
		postgrestest.Exec(t, db, `CREATE TRIGGER spoil BEFORE INSERT ON ralph.tasks FOR EACH ROW EXECUTE FUNCTION ralph.spoil()`)
		before := databaseState(t, db)

		out, err := e.run("db", "copy")
		assertExitOne(t, err)
		if err == nil || !strings.Contains(err.Error(), "verification failed: the target was not changed") {
			t.Fatalf("err = %v", err)
		}
		for _, want := range []string{"differences (2):", "  tasks 1: Title differs", "  tasks 2: Title differs"} {
			if !strings.Contains(out, want) {
				t.Errorf("report lacks %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "next:") || strings.Contains(out, "spoiled") {
			t.Errorf("report has next steps or a stored value:\n%s", out)
		}
		noSecrets(t, db, err.Error(), out, e.errOut.String())

		out, err = e.run("db", "copy", "--json")
		assertExitOne(t, err)
		var res dbCopyResult
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("invalid JSON %q: %v", out, err)
		}
		if len(res.Differences) != 2 || len(res.NextSteps) != 0 {
			t.Errorf("report = %+v", res)
		}
		if after := databaseState(t, db); !slices.Equal(after, before) {
			t.Errorf("the target changed to %q", after)
		}
	})
}

func TestDBCopyWithoutASource(t *testing.T) {
	t.Parallel()
	rt, out, errOut := testRuntime(t)
	e := &planEnv{t: t, rt: rt, out: out, errOut: errOut}
	missing := filepath.Join(rt.WorkDir, "missing", "plan.db")
	for name, tc := range map[string]struct{ path, want string }{
		"unset":     {"", "set storage.path"},
		"missing":   {missing, "no SQLite database at " + missing},
		"directory": {rt.WorkDir, "is a directory"},
	} {
		e.rt.Environ = []string{config.EnvVar("storage.path") + "=" + tc.path}
		_, err := e.run("db", "copy")
		assertExitOne(t, err)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	assertEmptyDir(t, rt.WorkDir)
}

func TestDBCopyUnreachableTarget(t *testing.T) {
	t.Parallel()
	const password = "hunter2secret"
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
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
	url := "postgres://ralph:" + password + "@" + l.Addr().String() + "/plan?sslmode=disable"
	e := newCopyEnv(t, url)
	e.refused(url, []string{"db", "copy"}, nil, "the PostgreSQL connection failed")
	e.rt.Environ = nil
	e.refused(url, []string{"db", "copy"}, nil, "set the environment variable RALPH_POSTGRES_URL")
}
