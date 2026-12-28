package cli

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/doctor"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
	"github.com/bengearig/ralph/internal/webhook"
)

func doctorServerEnv(t *testing.T) *serverEnv {
	t.Helper()
	e := newServerEnv(t)
	e.rt.Environ = []string{config.EnvVar("embeddings.provider") + "=none"}
	return e
}

// doctorHost is a server database with a usable key and the projects.
func doctorHost(t *testing.T, projects ...string) *serverEnv {
	t.Helper()
	e := doctorServerEnv(t)
	e.mustRun("principal", "add", "root", "--admin")
	e.createKey("root")
	for _, slug := range projects {
		e.mustRun("project", "create", slug)
	}
	return e
}

// doctor runs "server doctor" in both formats. The report names a check of one
// project "id slug".
func (e *serverEnv) doctor(args ...string) (doctor.Report, string, int) {
	e.t.Helper()
	status := func(err error) int {
		var exit *errs.ExitError
		switch {
		case err == nil:
			return 0
		case errors.As(err, &exit):
			return exit.Code
		}
		e.t.Fatalf("server doctor: %v", err)
		return 0
	}
	code := status(e.run(append([]string{"doctor", "--json"}, args...)...))
	var report doctor.Report
	if err := json.Unmarshal([]byte(e.out), &report); err != nil {
		e.t.Fatalf("invalid JSON %q: %v", e.out, err)
	}
	if got := status(e.run(append([]string{"doctor"}, args...)...)); got != code {
		e.t.Errorf("text exits %d, JSON %d", got, code)
	}
	if e.errOut != "" {
		e.t.Errorf("stderr = %q, want empty", e.errOut)
	}
	for i, c := range report.Checks {
		if c.Project != "" {
			if !strings.Contains(e.out, c.ID+" ("+c.Project+")") {
				e.t.Errorf("text does not name the project of %s %s:\n%s", c.ID, c.Project, e.out)
			}
			report.Checks[i].ID += " " + c.Project
		}
	}
	return report, e.out, code
}

// doctorExpectServer also holds the run to leaving the database and the working
// directory as they were.
func doctorExpectServer(e *serverEnv, wants map[string]expected, args ...string) {
	e.t.Helper()
	dirs := []string{e.rt.WorkDir}
	if e.db != "" {
		dir := filepath.Dir(e.db)
		for _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist); _, err = os.Stat(dir) {
			dir = filepath.Dir(dir)
		}
		dirs = append(dirs, dir)
	}
	before := snapshot(e.t, dirs...)
	report, _, code := e.doctor(args...)
	if after := snapshot(e.t, dirs...); !maps.Equal(before, after) {
		e.t.Errorf("files changed: %d paths before, %d after", len(before), len(after))
	}
	checkDoctorReport(e.t, report, code, wants)
}

// unreadableServer is what follows a server.database check that leaves nothing to read.
func unreadableServer(database expected) map[string]expected {
	skipped := want(doctorSkipped, "needs server.database")
	return map[string]expected{
		"server.config":       want(doctorOK),
		"server.database":     database,
		"server.api-keys":     skipped,
		"server.projects":     skipped,
		"server.listen":       want(doctorOK),
		"services.webhooks":   skipped,
		"delivery.deliveries": skipped,
		"delivery.index":      skipped,
		"delivery.events":     skipped,
	}
}

func TestDoctorServerHealthy(t *testing.T) {
	t.Parallel()
	e := doctorHost(t, "alpha")
	assertEmptyDir(t, e.rt.WorkDir)
	wants := map[string]expected{
		"server.config":             want(doctorOK),
		"server.database":           want(doctorOK, e.db, "is current"),
		"server.api-keys":           want(doctorOK, "1 usable API key"),
		"server.projects":           want(doctorOK, "1 project"),
		"server.listen":             want(doctorOK, "serve listens on 127.0.0.1:"),
		"services.issue-tracker":    want(doctorSkipped),
		"services.task-manager":     want(doctorSkipped),
		"services.webhooks alpha":   want(doctorOK, "no active webhooks"),
		"services.embeddings":       want(doctorSkipped),
		"delivery.deliveries alpha": want(doctorOK, "0 queued"),
		"delivery.index alpha":      want(doctorOK, "0 queued"),
		"delivery.events alpha":     want(doctorOK, "0 event(s)"),
	}
	doctorExpectServer(e, wants)
	report, _, code := e.doctor()
	if code != 0 || report.Failures != 0 || report.Warnings != 0 || len(report.Checks) != len(wants) {
		t.Errorf("exit %d, report %+v", code, report)
	}
	assertEmptyDir(t, e.rt.WorkDir)
}

func TestDoctorServerDatabase(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		setup func(t *testing.T, e *serverEnv)
		want  expected
	}{
		"no path": {
			setup: func(_ *testing.T, e *serverEnv) { e.db = "" },
			want:  want(doctorFailure, "no database path: set storage.path", config.EnvVar("storage.path")),
		},
		"missing": {
			setup: func(t *testing.T, e *serverEnv) { removeFile(t, e.db) },
			want:  want(doctorFailure, "does not exist", "ralph server principal add"),
		},
		"missing directory": {
			setup: func(_ *testing.T, e *serverEnv) { e.db = filepath.Join(filepath.Dir(e.db), "no", "server.db") },
			want:  want(doctorFailure, "does not exist"),
		},
		"older schema": {
			setup: func(t *testing.T, e *serverEnv) {
				execSQL(t, e.db, `DELETE FROM schema_migrations WHERE version = (SELECT MAX(version) FROM schema_migrations)`)
			},
			want: want(doctorWarning, "serve migrates it after writing a backup", `start "ralph serve"`),
		},
		"newer schema": {
			setup: func(t *testing.T, e *serverEnv) {
				execSQL(t, e.db, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (9999, 'later', '')`)
			},
			want: want(doctorFailure, "version 9999 is newer", "upgrade ralph"),
		},
		"not a ralph database": {
			setup: func(t *testing.T, e *serverEnv) { writeFile(t, e.db, strings.Repeat("text\n", 200)) },
			want:  want(doctorFailure, "not a ralph database", "the server's database"),
		},
		"unsafe file system": {
			setup: func(_ *testing.T, e *serverEnv) { e.rt.DetectFileSystem = detectNFS },
			want:  want(doctorFailure, "is on a nfs file system", "storage.allow_unsafe_path"),
		},
		"unset Postgres URL": {
			setup: func(_ *testing.T, e *serverEnv) {
				e.rt.Environ = append(e.rt.Environ, config.EnvVar("storage.driver")+"=postgres")
			},
			want: want(doctorFailure, "RALPH_POSTGRES_URL", "storage.postgres.url_env"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := doctorHost(t, "alpha")
			c.setup(t, e)
			doctorExpectServer(e, unreadableServer(c.want))
		})
	}
}

func TestDoctorServerRelativePath(t *testing.T) {
	t.Parallel()
	e := doctorHost(t, "alpha")
	data, err := os.ReadFile(e.db)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(e.rt.WorkDir, "data", "plan.db"), string(data))
	e.db = filepath.Join("data", "plan.db")
	report, _, code := e.doctor()
	checkDoctorReport(t, report, code, map[string]expected{
		"server.database": want(doctorOK, filepath.Join(e.rt.WorkDir, "data", "plan.db")),
	})
}

func TestDoctorServerConfig(t *testing.T) {
	t.Parallel()
	e := doctorHost(t, "alpha")
	path := filepath.Join(t.TempDir(), "server.yaml")
	writeFile(t, path, "no_such_setting: true\n")
	skipped := want(doctorSkipped, "needs server.config")
	unread := want(doctorSkipped, "needs server.database")
	doctorExpectServer(e, map[string]expected{
		"server.config":          want(doctorFailure, "no_such_setting", "edit the file"),
		"server.database":        skipped,
		"server.api-keys":        unread,
		"server.projects":        unread,
		"server.listen":          skipped,
		"services.issue-tracker": skipped,
		"services.task-manager":  skipped,
		"services.webhooks":      unread,
		"services.embeddings":    skipped,
		"delivery.deliveries":    unread,
		"delivery.index":         unread,
		"delivery.events":        unread,
	}, "--config", path)

	writeFile(t, path, "storage:\n  path: "+e.db+"\nserver:\n  listen: 0.0.0.0:8080\n")
	e.db = ""
	doctorExpectServer(e, map[string]expected{
		"server.database": want(doctorOK),
		"server.listen":   want(doctorOK, "0.0.0.0:8080", "--allow-non-loopback"),
	}, "--config", path)
}

func TestDoctorServerKeys(t *testing.T) {
	t.Parallel()
	const fix = "ralph server key create <principal>"
	e := doctorServerEnv(t)
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	e.clock = func() time.Time { return now }
	keys := func(w expected) {
		t.Helper()
		doctorExpectServer(e, map[string]expected{"server.api-keys": w})
	}
	e.mustRun("principal", "add", "alice")
	keys(want(doctorFailure, "no API key is usable", fix))
	revoked := e.createKey("alice")
	e.mustRun("key", "revoke", revoked.Prefix, "--yes")
	keys(want(doctorFailure, fix))
	e.createKey("alice", "--expires", "1h")
	keys(want(doctorOK, "1 usable API key"))
	now = now.Add(time.Hour)
	keys(want(doctorFailure, fix))
}

func TestDoctorServerKeysOfDisabledPrincipals(t *testing.T) {
	t.Parallel()
	e := doctorServerEnv(t)
	// The helper holds a failed check to exit code 3.
	keys := func(w expected) {
		t.Helper()
		doctorExpectServer(e, map[string]expected{"server.api-keys": w})
	}
	e.mustRun("principal", "add", "alice")
	e.createKey("alice")
	e.mustRun("principal", "disable", "alice")
	keys(want(doctorFailure, "belongs to an enabled principal", "ralph server key create <principal>",
		"ralph server principal add <name>", "ralph server principal enable <name>"))

	e.mustRun("principal", "enable", "alice")
	keys(want(doctorOK, "1 usable API key"))

	e.mustRun("principal", "add", "bob")
	e.createKey("bob")
	e.mustRun("principal", "disable", "alice")
	keys(want(doctorOK, "1 usable API key"))
}

func TestDoctorServerWithoutProjects(t *testing.T) {
	t.Parallel()
	e := doctorHost(t)
	none := want(doctorSkipped, "the database holds no project")
	doctorExpectServer(e, map[string]expected{
		"server.projects":     want(doctorWarning, "holds no project", "ralph server project create"),
		"services.webhooks":   none,
		"delivery.deliveries": none,
		"delivery.index":      none,
		"delivery.events":     none,
	})

	e.mustRun("project", "create", "alpha")
	e.mustRun("project", "archive", "alpha")
	archived := want(doctorSkipped, "every project is archived")
	doctorExpectServer(e, map[string]expected{
		"server.projects":         want(doctorOK),
		"services.webhooks alpha": want(doctorOK),
		"delivery.deliveries":     archived,
		"delivery.index":          archived,
		"delivery.events":         archived,
	})
}

// queueTrouble leaves in the project a webhook without its secret, an event not
// dispatched, a failed delivery of it and a failed index item.
func queueTrouble(t *testing.T, db, slug string) {
	t.Helper()
	ctx, now := t.Context(), time.Now().UTC()
	st := openStore(t, db)
	projects, err := st.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(projects, func(p domain.Project) bool { return p.Slug == slug })
	if i < 0 {
		t.Fatalf("no project %s", slug)
	}
	id := projects[i].ID
	hook := webhook.Subscription{
		ProjectID: id, Name: "alerts", URL: "https://hooks.example.test/x", SecretEnv: "UNSET_SECRET", Active: true,
	}
	recorded := event.Event{
		ProjectID: id, Type: event.DocumentCreated, Version: 1, Kind: domain.KindDocument, ResourceID: 1,
		Payload: json.RawMessage(`{}`),
	}
	if err := errors.Join(
		st.CreateWebhook(ctx, &hook),
		st.SetConsumerMark(ctx, id, webhook.NotifierName, 0),
		st.AppendEvent(ctx, &recorded),
	); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(
		st.CreateDeliveries(ctx, []event.Delivery{{EventID: recorded.ID, Consumer: webhook.NotifierName}}),
		// An owner has one inbox row in the whole database.
		st.EnqueueIndex(ctx, id, store.Owner{Kind: domain.KindDocument, ID: id}, now),
	); err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Hour)
	deliveries, err := st.ClaimDeliveries(ctx, event.ClaimOptions{
		ProjectID: id, Consumers: []string{webhook.NotifierName}, Now: later, Lease: time.Minute,
	})
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("claimed %v, %v", deliveries, err)
	}
	items, err := st.ClaimIndexItems(ctx, store.ClaimIndexOptions{ProjectID: id, Now: later, Lease: time.Minute})
	if err != nil || len(items) != 1 {
		t.Fatalf("claimed %v, %v", items, err)
	}
	if err := errors.Join(
		st.FailDelivery(ctx, deliveries[0].ID, "the hook answered 500", later),
		st.FailIndexItem(ctx, items[0].ID, "the embedder answered 503", later),
		st.Close(),
	); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorServerProjectWarnings(t *testing.T) {
	t.Parallel()
	e := doctorHost(t, "alpha", "beta", "gamma")
	queueTrouble(t, e.db, "beta")
	queueTrouble(t, e.db, "gamma")
	e.mustRun("project", "archive", "gamma")

	secret := want(doctorWarning, "UNSET_SECRET (secret of webhook alerts) is not set", "set UNSET_SECRET")
	wants := map[string]expected{
		"services.webhooks alpha":   want(doctorOK),
		"services.webhooks beta":    secret,
		"services.webhooks gamma":   secret,
		"delivery.deliveries alpha": want(doctorOK),
		"delivery.deliveries beta": want(doctorWarning, "1 queued, 1 failed", "the hook answered 500",
			"ralph serve retries with backoff", "POST /v1/projects/beta/webhooks/"),
		"delivery.index alpha":  want(doctorOK),
		"delivery.index beta":   want(doctorWarning, "1 queued, 1 failed", "503", `run "ralph server reindex beta"`),
		"delivery.events alpha": want(doctorOK),
		"delivery.events beta":  want(doctorOK, "1 event(s) not dispatched yet"),
	}
	doctorExpectServer(e, wants)
	report, _, code := e.doctor()
	var queued []string
	for _, c := range report.Checks {
		if c.Group == "delivery" {
			queued = append(queued, c.Project)
		}
	}
	if code != 0 || slices.Contains(queued, "gamma") {
		t.Errorf("exit %d and the queues of %v, want 0 without the archived project", code, queued)
	}

	e.rt.Environ = append(e.rt.Environ, config.EnvVar("server.processor")+"=false", "UNSET_SECRET=s3cret")
	wants["services.webhooks beta"] = want(doctorOK)
	wants["services.webhooks gamma"] = want(doctorOK)
	wants["delivery.deliveries beta"] = want(doctorWarning, "set server.processor to true")
	wants["delivery.events beta"] = want(doctorWarning, "1 event(s) not dispatched yet", "set server.processor to true")
	doctorExpectServer(e, wants)
	if _, text, _ := e.doctor(); strings.Contains(text, "s3cret") {
		t.Errorf("output holds the secret:\n%s", text)
	}
}

func TestDoctorServerServices(t *testing.T) {
	t.Parallel()
	e := doctorHost(t)
	e.rt.Environ = append(e.rt.Environ,
		config.EnvVar("issue_tracker.provider")+"=github",
		config.EnvVar("pr.provider")+"=github",
	)
	report, _, code := e.doctor()
	checkDoctorReport(t, report, code, map[string]expected{
		"services.issue-tracker": want(doctorWarning, "issue_tracker.github.token_env"),
	})
	for _, c := range report.Checks {
		if c.ID == "services.pr" {
			t.Errorf("a server has no pull request check: %+v", c)
		}
	}
}

func TestDoctorServerPostgres(t *testing.T) {
	t.Parallel()
	db := postgrestest.Database(t)
	e := newPostgresServerEnv(t, db)
	e.rt.Environ = append(e.rt.Environ, config.EnvVar("embeddings.provider")+"=none")
	e.rt.PostgresOptions = []postgres.Option{postgres.WithMaxConns(postgrestest.MaxConns)}
	expect := func(wants map[string]expected) {
		t.Helper()
		before := postgrestest.Strings(t, db, `SELECT nspname FROM pg_namespace ORDER BY 1`)
		doctorExpectServer(e, wants)
		if after := postgrestest.Strings(t, db, `SELECT nspname FROM pg_namespace ORDER BY 1`); !slices.Equal(after, before) {
			t.Errorf("the database changed from %q to %q", before, after)
		}
		_, text, _ := e.doctor()
		noSecrets(t, db, text)
	}

	expect(unreadableServer(want(doctorFailure, "ralph db migrate")))
	e.migrate()
	e.mustRun("principal", "add", "root", "--admin")
	e.createKey("root")
	e.mustRun("project", "create", "alpha")
	expect(map[string]expected{
		"server.database":           want(doctorOK, "the Postgres database: schema is current"),
		"server.api-keys":           want(doctorOK),
		"server.projects":           want(doctorOK),
		"delivery.deliveries alpha": want(doctorOK),
	})

	environ := e.rt.Environ
	e.rt.Environ = append(slices.Clone(environ), config.EnvVar("storage.postgres.vector_dimensions")+"=3")
	expect(map[string]expected{
		"server.database": want(doctorWarning, "create chunks_embedding_hnsw_3", `"ralph db migrate"`),
		"server.api-keys": want(doctorOK),
	})
	e.rt.Environ = environ

	postgrestest.Exec(t, db, `INSERT INTO ralph.schema_migrations (version, name, applied_at) VALUES (9999, 'later', '')`)
	expect(unreadableServer(want(doctorFailure, "newer than this build", "upgrade ralph")))
}
