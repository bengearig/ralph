package cli

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
	"github.com/bengearig/ralph/internal/storecheck"
)

const planStateQuery = `SELECT concat_ws('|', 'project', id, slug, name, updated_at) FROM ralph.projects
	UNION ALL SELECT concat_ws('|', 'repository', id, project_id, name, base_branch, is_primary) FROM ralph.repositories
	UNION ALL SELECT concat_ws('|', 'meta', key, value) FROM ralph.store_meta
	ORDER BY 1`

// newPostgresCheckout is a directory whose settings name the project slug, or
// none when it is empty, in the database at url.
func newPostgresCheckout(t *testing.T, url, slug string) *planEnv {
	t.Helper()
	rt, out, errOut := testRuntime(t)
	rt.Environ = []string{"RALPH_POSTGRES_URL=" + url}
	body := "storage:\n  driver: postgres\n"
	if slug != "" {
		body += "  postgres:\n    project: " + slug + "\n"
	}
	writeFile(t, config.ProjectPath(rt.WorkDir), body+"embeddings:\n  provider: none\n")
	return &planEnv{t: t, rt: rt, out: out, errOut: errOut}
}

// refused runs args, which must fail with every one of want, wrapping is unless
// it is nil, and without naming the connection URL or its password.
func (e *planEnv) refused(url string, args []string, is error, want ...string) {
	e.t.Helper()
	out, err := e.run(args...)
	if err == nil {
		e.t.Fatalf("%v succeeded: %s", args, out)
	}
	if is != nil && !errors.Is(err, is) {
		e.t.Errorf("%v: err = %v, want %v", args, err, is)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			e.t.Errorf("%v: err = %q, want it to contain %q", args, err, w)
		}
	}
	noSecrets(e.t, url, err.Error(), out, e.errOut.String())
}

func noSecrets(t *testing.T, dsn string, texts ...string) {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("the server URL could not be parsed")
	}
	password, _ := u.User.Password()
	for _, text := range texts {
		if strings.Contains(text, dsn) || password != "" && strings.Contains(text, password) {
			t.Errorf("%q holds the connection URL or password", text)
		}
	}
}

// noRecord checks that the checkout holds only its config.
func (e *planEnv) noRecord() {
	e.t.Helper()
	got := dirNames(e.t, filepath.Join(e.rt.WorkDir, names.ProjectDir))
	if want := []string{filepath.Base(config.ProjectPath(e.rt.WorkDir))}; !slices.Equal(got, want) {
		e.t.Errorf("%s holds %v, want %v", names.ProjectDir, got, want)
	}
}

func TestPostgresProjects(t *testing.T) {
	t.Parallel()
	db := postgrestest.Database(t)
	state := func() []string { return postgrestest.Strings(t, db, planStateQuery) }
	unchanged := func(before []string) {
		t.Helper()
		if after := state(); !slices.Equal(after, before) {
			t.Errorf("the database changed from %q to %q", before, after)
		}
	}

	alpha := newPostgresCheckout(t, db, "alpha")
	for _, args := range [][]string{{"init", "--no-harness"}, {"status"}} {
		alpha.refused(db, args, nil, "ralph db migrate")
	}
	alpha.noRecord()
	alpha.mustRun("db", "migrate")
	empty := state()

	for _, args := range [][]string{{"status"}, {"initiative", "create", "Plan"}} {
		alpha.refused(db, args, store.ErrNotFound, "storage.postgres.project", `"alpha"`, `"ralph init"`)
	}
	unchanged(empty)
	alpha.noRecord()

	alpha.mustRun("init", "--no-harness", "--dry-run")
	unchanged(empty)

	if out := alpha.mustRun("init", "--no-harness"); strings.Contains(out, "ralph.db ") {
		t.Errorf("init reports a database file: %s", out)
	}
	created := state()
	name := filepath.Base(alpha.rt.WorkDir)
	if len(created) != 2 || !strings.HasPrefix(created[0], "project|") || !strings.Contains(created[0], "|alpha|"+name+"|") ||
		!strings.HasSuffix(created[1], "|"+name+"|main|t") {
		t.Fatalf("after init: %q", created)
	}
	rows := runInitCmd(t, alpha.rt, alpha.out, "--no-harness")
	for _, r := range rows {
		if !strings.HasSuffix(r, "unchanged") {
			t.Errorf("row %q, want unchanged", r)
		}
	}
	unchanged(created)

	alpha.mustRun("initiative", "create", "Plan")
	alpha.mustRun("milestone", "create", "I-1", "Work")
	alpha.mustRun("task", "create", "M-1", "Do it", "--description", "d", "--criteria", "c")
	if out := alpha.mustRun("task", "show", "T-1"); !strings.Contains(out, "Do it") {
		t.Errorf("task show = %q", out)
	}

	beta := newPostgresCheckout(t, db, "beta")
	beta.mustRun("init", "--no-harness")
	beta.mustRun("status")
	if got := postgrestest.Strings(t, db, `SELECT slug FROM ralph.projects ORDER BY id`); !slices.Equal(got, []string{"alpha", "beta"}) {
		t.Errorf("projects = %v", got)
	}

	before := state()
	mistyped := newPostgresCheckout(t, db, "alpah")
	for _, args := range [][]string{{"status"}, {"task", "create", "M-1", "Lost"}, {"task", "show", "T-1"}, {"mcp"}} {
		mistyped.refused(db, args, store.ErrNotFound, "storage.postgres.project", `"alpah"`, `"ralph init"`)
	}
	mistyped.noRecord()

	unset := newPostgresCheckout(t, db, "")
	for _, args := range [][]string{{"status"}, {"task", "create", "M-1", "Lost"}, {"init"}, {"init", "--dry-run"}} {
		unset.refused(db, args, domain.ErrInvalid, "storage.postgres.project: not set")
	}
	unset.noRecord()
	unchanged(before)
	if got := postgrestest.Strings(t, db, `SELECT title FROM ralph.tasks`); !slices.Equal(got, []string{"Do it"}) {
		t.Errorf("tasks = %v", got)
	}

	// A project the server creates has no repository.
	postgrestest.Exec(t, db, `INSERT INTO ralph.projects (stable_id, slug, name, created_at, updated_at)
		SELECT 'hosted', 'hosted', 'Hosted', created_at, updated_at FROM ralph.projects WHERE slug = 'alpha'`)
	hosted := newPostgresCheckout(t, db, "hosted")
	hosted.refused(db, []string{"status"}, store.ErrNotFound, "no primary repository", `"ralph init"`)
	hosted.mustRun("init", "--no-harness")
	hosted.mustRun("status")

	record := storecheck.Path(filepath.Join(alpha.rt.WorkDir, names.ProjectDir))
	if err := os.WriteFile(record, []byte("zzz\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	alpha.refused(db, []string{"status"}, storecheck.ErrStoreChanged,
		"last used store zzz", "the Postgres database holds store")
}

func TestPostgresReportsABusyDatabase(t *testing.T) {
	t.Parallel()
	db := postgrestest.Database(t)
	e := newPostgresCheckout(t, db, "alpha")
	e.mustRun("db", "migrate")
	e.mustRun("init", "--no-harness")
	// The first command records the store identifier, which is a write.
	e.mustRun("status")
	writer, err := postgres.Open(t.Context(), db, postgres.WithMaxConns(postgrestest.MaxConns))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	e.rt.PostgresOptions = []postgres.Option{postgres.WithLockTimeout(50 * time.Millisecond)}
	err = writer.InTx(t.Context(), func(store.Store) error {
		out, err := e.run("initiative", "create", "Plan")
		assertExitOne(t, err)
		if !errors.Is(err, store.ErrBusy) || !strings.Contains(err.Error(), store.ErrBusy.Error()) || out != "" {
			t.Errorf("initiative create: %q, %v; want the database reported busy", out, err)
		}
		if _, err := e.run("status"); err != nil {
			t.Errorf("status while another process writes: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPostgresInitRace(t *testing.T) {
	t.Parallel()
	db := postgrestest.Database(t)
	checkouts := []*planEnv{newPostgresCheckout(t, db, "shared"), newPostgresCheckout(t, db, "shared")}
	checkouts[0].mustRun("db", "migrate")

	var wg sync.WaitGroup
	errs := make([]error, len(checkouts))
	for i, c := range checkouts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = Execute(context.Background(), c.rt, []string{"init", "--no-harness"})
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	got := postgrestest.Strings(t, db, `SELECT format('%s %s %s', p.slug, COUNT(r.id), COUNT(r.id) FILTER (WHERE r.is_primary))
		FROM ralph.projects p LEFT JOIN ralph.repositories r ON r.project_id = p.id GROUP BY p.id, p.slug`)
	if want := []string{"shared 1 1"}; !slices.Equal(got, want) {
		t.Errorf("projects and repositories = %v, want %v", got, want)
	}
}
