package cli

import (
	"database/sql"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/doctor"
	"github.com/bengearig/ralph/internal/names"
)

const (
	doctorOK      = doctor.OK
	doctorWarning = doctor.Warning
	doctorFailure = doctor.Failure
	doctorSkipped = doctor.Skipped
)

// expected is what one check of a report must be.
type expected struct {
	status doctor.Status
	// says are in the message or the fix.
	says []string
}

func want(status doctor.Status, says ...string) expected { return expected{status, says} }

// doctorExpect runs doctor, holds it to leaving the checkout as it was and
// compares the checks that wants names.
func doctorExpect(e *planEnv, wants map[string]expected) {
	e.t.Helper()
	before := snapshot(e.t, e.rt.WorkDir)
	report, code := doctorRun(e)
	if after := snapshot(e.t, e.rt.WorkDir); !maps.Equal(before, after) {
		for path := range after {
			if before[path] != after[path] {
				e.t.Errorf("%s changed", path)
			}
		}
		e.t.Errorf("%d paths before, %d after", len(before), len(after))
	}
	checkDoctorReport(e.t, report, code, wants)
}

// checkDoctorReport compares the checks that wants names, and the exit status
// with the report.
func checkDoctorReport(t *testing.T, report doctor.Report, code int, wants map[string]expected) {
	t.Helper()
	failed, seen := 0, 0
	for _, c := range report.Checks {
		if c.Status == doctor.Failure {
			failed = exitCheckFailed
		}
		w, ok := wants[c.ID]
		if !ok {
			continue
		}
		seen++
		if c.Status != w.status {
			t.Errorf("%s = %s %q, want %s", c.ID, c.Status, c.Message, w.status)
		}
		for _, s := range w.says {
			if !strings.Contains(c.Message+"\n"+c.Fix, s) {
				t.Errorf("%s = %q, fix %q, want %q", c.ID, c.Message, c.Fix, s)
			}
		}
		if problem := c.Status == doctor.Warning || c.Status == doctor.Failure; problem == (c.Fix == "") {
			t.Errorf("%s is %s with the fix %q", c.ID, c.Status, c.Fix)
		}
	}
	if seen != len(wants) {
		t.Errorf("report lacks a check of %v: %+v", wants, report.Checks)
	}
	if code != failed {
		t.Errorf("exit %d, want %d", code, failed)
	}
}

// doctorProject is an initialised project on a published branch.
func doctorProject(t *testing.T) (*planEnv, string) {
	t.Helper()
	e := doctorEnv(t)
	initRepo(t, e.rt.WorkDir)
	initProject(t, e.rt)
	return e, filepath.Join(e.rt.WorkDir, names.ProjectDir, "ralph.db")
}

func execSQL(t *testing.T, db, query string) {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := conn.ExecContext(t.Context(), query); err != nil {
		t.Fatal(err)
	}
}

func setConfig(t *testing.T, e *planEnv, body string) {
	t.Helper()
	writeFile(t, config.ProjectPath(e.rt.WorkDir), body)
}

func removeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorSQLiteDatabase(t *testing.T) {
	t.Parallel()
	skippedAfter := func(check expected) map[string]expected {
		return map[string]expected{
			"database.path":       want(doctorOK),
			"database.schema":     check,
			"database.project":    want(doctorSkipped, "needs database.schema"),
			"database.store-id":   want(doctorSkipped, "needs database.schema"),
			"git.base-branch":     want(doctorSkipped, "needs database.project"),
			"delivery.deliveries": want(doctorSkipped, "needs database.project"),
			"delivery.index":      want(doctorSkipped, "needs database.project"),
			"delivery.events":     want(doctorSkipped, "needs database.project"),
		}
	}
	for name, c := range map[string]struct {
		setup func(t *testing.T, e *planEnv, db string)
		want  map[string]expected
	}{
		"healthy": {
			setup: func(_ *testing.T, e *planEnv, _ string) { e.mustRun("status") },
			want: map[string]expected{
				"database.path":     want(doctorOK, "ralph.db"),
				"database.schema":   want(doctorOK, "is current"),
				"database.project":  want(doctorOK, "project "),
				"database.store-id": want(doctorOK, "last used"),
				"git.base-branch":   want(doctorOK, "level with origin/main", "nothing was fetched"),
			},
		},
		"no store identifier": {
			want: map[string]expected{"database.store-id": want(doctorOK, "no identifier yet")},
		},
		"empty record and no store identifier": {
			setup: func(t *testing.T, e *planEnv, _ string) { writeFile(t, e.recordPath(), " \n") },
			want:  map[string]expected{"database.store-id": want(doctorOK, "no identifier yet")},
		},
		"unreadable record and no store identifier": {
			setup: func(t *testing.T, e *planEnv, _ string) {
				if err := os.Mkdir(e.recordPath(), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			want: map[string]expected{"database.store-id": want(doctorOK, "no identifier yet")},
		},
		"no record of the store": {
			setup: func(t *testing.T, e *planEnv, _ string) {
				e.mustRun("status")
				removeFile(t, e.recordPath())
			},
			want: map[string]expected{"database.store-id": want(doctorOK, "no record")},
		},
		"missing": {
			setup: func(t *testing.T, _ *planEnv, db string) { removeFile(t, db) },
			want:  skippedAfter(want(doctorFailure, "does not exist", `"ralph init"`)),
		},
		"older schema": {
			setup: func(t *testing.T, _ *planEnv, db string) {
				execSQL(t, db, `DELETE FROM schema_migrations WHERE version = (SELECT MAX(version) FROM schema_migrations)`)
			},
			want: skippedAfter(want(doctorWarning, "the next command migrates it after writing a backup")),
		},
		"no migration applied": {
			setup: func(t *testing.T, _ *planEnv, db string) { execSQL(t, db, `DELETE FROM schema_migrations`) },
			want:  skippedAfter(want(doctorWarning, "version 0 is behind", "the next command migrates it")),
		},
		"newer schema": {
			setup: func(t *testing.T, _ *planEnv, db string) {
				execSQL(t, db, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (9999, 'later', '')`)
			},
			want: skippedAfter(want(doctorFailure, "version 9999 is newer", "upgrade ralph")),
		},
		"not a ralph database": {
			setup: func(t *testing.T, _ *planEnv, db string) {
				removeFile(t, db)
				execSQL(t, db, `CREATE TABLE other (id INTEGER)`)
			},
			want: skippedAfter(want(doctorFailure, "not a ralph database")),
		},
		"not SQLite": {
			setup: func(t *testing.T, _ *planEnv, db string) { writeFile(t, db, strings.Repeat("text\n", 200)) },
			want:  skippedAfter(want(doctorFailure, "not a ralph database")),
		},
		"a directory": {
			setup: func(t *testing.T, e *planEnv, _ string) { setConfig(t, e, "storage:\n  path: .ralph\n") },
			want:  skippedAfter(want(doctorFailure, "is a directory")),
		},
		"unsafe file system": {
			setup: func(_ *testing.T, e *planEnv, _ string) { e.rt.DetectFileSystem = detectNFS },
			want: map[string]expected{
				"database.path":     want(doctorFailure, "is on a nfs file system", "storage.allow_unsafe_path"),
				"database.schema":   want(doctorSkipped, "needs database.path"),
				"database.project":  want(doctorSkipped, "needs database.schema"),
				"database.store-id": want(doctorSkipped, "needs database.schema"),
				"git.base-branch":   want(doctorSkipped, "needs database.project"),
			},
		},
		"no project": {
			setup: func(t *testing.T, _ *planEnv, db string) {
				removeFile(t, db)
				createProjects(t, db)
			},
			want: map[string]expected{
				"database.schema":   want(doctorOK),
				"database.project":  want(doctorWarning, "no project"),
				"database.store-id": want(doctorOK, "no identifier"),
				"git.base-branch":   want(doctorOK, "level with origin/main"),
			},
		},
		"several projects": {
			setup: func(t *testing.T, _ *planEnv, db string) { createProjects(t, db, "second") },
			want: map[string]expected{
				"database.project":  want(doctorFailure, "the database holds 2 projects and one must be selected"),
				"database.store-id": want(doctorOK),
				"git.base-branch":   want(doctorSkipped, "needs database.project"),
			},
		},
		"mismatched store": {
			setup: func(t *testing.T, e *planEnv, _ string) {
				e.mustRun("status")
				writeFile(t, e.recordPath(), "zzz\n")
			},
			want: map[string]expected{
				"database.store-id": want(doctorFailure, "this checkout last used store zzz, but ",
					"if the change is intended, delete "),
			},
		},
		"connected": {
			setup: func(t *testing.T, e *planEnv, _ string) {
				setConfig(t, e, "remote:\n  url: http://127.0.0.1:1\n  project: plan\n")
			},
			want: map[string]expected{
				"database.path":       want(doctorSkipped, "remote.url is set"),
				"database.schema":     want(doctorSkipped, "remote.url is set"),
				"database.project":    want(doctorSkipped, "remote.url is set"),
				"database.store-id":   want(doctorSkipped, "remote.url is set"),
				"server.api-key":      want(doctorFailure, "not approved on this machine", "ralph connect"),
				"server.server":       want(doctorSkipped, "needs server.api-key"),
				"git.base-branch":     want(doctorSkipped, "needs server.repository"),
				"delivery.deliveries": want(doctorSkipped, "needs server.server"),
				"delivery.index":      want(doctorSkipped, "remote.url is set"),
				"delivery.events":     want(doctorSkipped, "remote.url is set"),
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, db := doctorProject(t)
			if c.setup != nil {
				c.setup(t, e, db)
			}
			doctorExpect(e, c.want)
		})
	}
}

func TestDoctorArchivedProject(t *testing.T) {
	t.Parallel()
	e, _ := doctorProject(t)
	e.mustRun("status")
	active, _ := doctorRun(e)
	slug := e.administerLocal("archive")

	fix := `have an admin run "ralph server project unarchive ` + slug + `"`
	doctorExpect(e, map[string]expected{
		"database.project":    want(doctorFailure, `project "`+slug+`" is archived`, fix),
		"database.store-id":   want(doctorOK, "last used"),
		"git.base-branch":     want(doctorOK, "level with origin/main"),
		"services.webhooks":   want(doctorOK),
		"delivery.deliveries": want(doctorOK),
		"delivery.index":      want(doctorOK),
		"delivery.events":     want(doctorOK),
	})
	archived, code := doctorRun(e)
	if code != exitCheckFailed || archived.Failures != 1 || archived.Warnings != active.Warnings {
		t.Errorf("exit %d, %d failure(s), %d warning(s): %+v", code, archived.Failures, archived.Warnings, archived.Checks)
	}
	status := func(r doctor.Report) map[string]doctor.Status {
		m := map[string]doctor.Status{}
		for _, c := range r.Checks {
			if c.ID != "database.project" {
				m[c.ID] = c.Status
			}
		}
		return m
	}
	if before, after := status(active), status(archived); !maps.Equal(before, after) {
		t.Errorf("other checks: %v, want %v", after, before)
	}

	e.administerLocal("unarchive")
	doctorExpect(e, map[string]expected{"database.project": want(doctorOK, "project "+slug)})
}

func TestDoctorStoreRecordWithoutIdentifier(t *testing.T) {
	t.Parallel()
	e, db := doctorProject(t)
	writeFile(t, e.recordPath(), "zzz\n")
	message := "this checkout last used store zzz, recorded in " + e.recordPath() + ", but " + db + " has no identifier"
	fix := "if the change is intended, delete " + e.recordPath() +
		"; otherwise point the storage settings back at store zzz"
	// doctorExpect holds the record and the database to being unchanged.
	doctorExpect(e, map[string]expected{"database.store-id": want(doctorFailure, message, fix)})
}

func TestDoctorBaseBranch(t *testing.T) {
	t.Parallel()
	commit := func(t *testing.T, dir string) { gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "more") }
	behind := func(t *testing.T, e *planEnv) {
		dir := e.rt.WorkDir
		commit(t, dir)
		gitIn(t, dir, "push", "-q", "origin", "main")
		gitIn(t, dir, "reset", "-q", "--soft", "HEAD~1")
	}
	for name, c := range map[string]struct {
		setup func(*testing.T, *planEnv)
		want  expected
	}{
		"missing local branch": {
			setup: func(t *testing.T, e *planEnv) {
				gitIn(t, e.rt.WorkDir, "checkout", "-q", "-b", "other")
				gitIn(t, e.rt.WorkDir, "branch", "-q", "-D", "main")
			},
			want: want(doctorFailure, "base branch main does not exist locally", "git branch main origin/main"),
		},
		"configured base branch": {
			setup: func(_ *testing.T, e *planEnv) {
				e.mustRun("project", "repo", "update", filepath.Base(e.rt.WorkDir), "--base-branch", "trunk")
			},
			want: want(doctorFailure, "base branch trunk does not exist locally", "ralph project repo update"),
		},
		"behind and refusing": {
			setup: behind,
			want: want(doctorFailure, "1 commit(s) behind origin/main", "nothing was fetched", `"ralph sync"`,
				"git pull --ff-only origin main"),
		},
		"behind and syncing": {
			setup: func(t *testing.T, e *planEnv) {
				behind(t, e)
				setConfig(t, e, "git:\n  stale_base: sync\n")
			},
			want: want(doctorWarning, "1 commit(s) behind origin/main", "fast-forwards", `"ralph sync"`),
		},
		"ahead": {
			setup: func(t *testing.T, e *planEnv) { commit(t, e.rt.WorkDir) },
			want:  want(doctorOK, "1 commit(s) ahead of origin/main", "nothing was fetched"),
		},
		"diverged": {
			setup: func(t *testing.T, e *planEnv) {
				behind(t, e)
				gitIn(t, e.rt.WorkDir, "commit", "-q", "--allow-empty", "-m", "other")
			},
			want: want(doctorFailure, "have diverged (1 ahead, 1 behind)", "git pull --rebase origin main"),
		},
		"never fetched": {
			setup: func(t *testing.T, e *planEnv) { gitIn(t, e.rt.WorkDir, "update-ref", "-d", "refs/remotes/origin/main") },
			want:  want(doctorWarning, "origin/main was never fetched", "git fetch origin main"),
		},
		"no remote": {
			setup: func(t *testing.T, e *planEnv) { gitIn(t, e.rt.WorkDir, "remote", "remove", "origin") },
			want:  want(doctorFailure, `no git remote "origin"`, "git remote add origin"),
		},
		"configured remote": {
			setup: func(t *testing.T, e *planEnv) { setConfig(t, e, "git:\n  remote: upstream\n") },
			want:  want(doctorFailure, `no git remote "upstream"`),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _ := doctorProject(t)
			c.setup(t, e)
			doctorExpect(e, map[string]expected{"git.base-branch": c.want})
		})
	}
}

func TestDoctorUnusablePostgres(t *testing.T) {
	t.Parallel()
	const password = "hunter2secret"
	// Held open, so that no parallel test is given the port between two runs.
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	url := "postgres://ralph:" + password + "@" + l.Addr().String() + "/plan?sslmode=disable"
	for name, c := range map[string]struct {
		environ      []string
		path, schema expected
	}{
		"unset variable": {
			path:   want(doctorFailure, "RALPH_POSTGRES_URL", "storage.postgres.url_env"),
			schema: want(doctorSkipped, "needs database.path"),
		},
		"no server": {
			environ: []string{"RALPH_POSTGRES_URL=" + url},
			path:    want(doctorOK, "the Postgres database"),
			schema:  want(doctorFailure, "the PostgreSQL connection failed", "RALPH_POSTGRES_URL"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := doctorEnv(t)
			initRepo(t, e.rt.WorkDir)
			e.rt.Environ = append(e.rt.Environ, c.environ...)
			setConfig(t, e, "storage:\n  driver: postgres\n  postgres:\n    project: plan\n")
			doctorExpect(e, map[string]expected{
				"database.path":     c.path,
				"database.schema":   c.schema,
				"database.project":  want(doctorSkipped, "needs database.schema"),
				"database.store-id": want(doctorSkipped, "needs database.schema"),
				"git.base-branch":   want(doctorSkipped, "needs database.project"),
			})
			out, _ := e.run("doctor", "--json")
			if strings.Contains(out, password) {
				t.Errorf("output holds the password: %s", out)
			}
		})
	}
}
