package cli

import (
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/migrate/migratetest"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func TestServerProjectArchive(t *testing.T) {
	t.Parallel()
	e := newServerEnv(t)
	e.mustRun("project", "create", "Alpha")
	e.mustRun("project", "create", "Beta")

	var first, again service.ProjectView
	e.mustJSON(&first, "project", "archive", "alpha")
	if first.ArchivedAt == "" || first.Slug != "alpha" {
		t.Fatalf("archived %+v", first)
	}
	e.mustJSON(&again, "project", "archive", "alpha")
	if again.ArchivedAt != first.ArchivedAt {
		t.Errorf("archiving again moved archived_at from %s to %s", first.ArchivedAt, again.ArchivedAt)
	}
	if out := e.mustRun("project", "archive", "alpha"); !regexp.MustCompile(`(?m)^Archived:\s+` + first.ArchivedAt + `$`).MatchString(out) {
		t.Errorf("output = %q", out)
	}
	out := e.mustRun("project", "list")
	for _, want := range []string{
		`(?m)^ID +SLUG +NAME +ARCHIVED$`, `(?m)^P-1 +alpha +Alpha +` + first.ArchivedAt + `$`, `(?m)^P-2 +beta +Beta +-$`,
	} {
		if !regexp.MustCompile(want).MatchString(out) {
			t.Errorf("list lacks %q:\n%s", want, out)
		}
	}

	for range 2 {
		var restored service.ProjectView
		e.mustJSON(&restored, "project", "unarchive", "alpha")
		if restored.ArchivedAt != "" || restored.Slug != "alpha" {
			t.Errorf("unarchived %+v", restored)
		}
	}
	if out := e.mustRun("project", "unarchive", "alpha"); !regexp.MustCompile(`(?m)^Archived:\s+-$`).MatchString(out) {
		t.Errorf("output = %q", out)
	}

	for _, action := range []string{"archive", "unarchive"} {
		err := e.run("project", action, "gamma")
		assertExitOne(t, err)
		if !errors.Is(err, store.ErrNotFound) || !strings.Contains(err.Error(), "no project has that slug") || e.out != "" {
			t.Errorf("%s of an unknown slug: %v, output %q", action, err, e.out)
		}
		if err := e.run("project", action); err == nil {
			t.Errorf("%s without a slug succeeded", action)
		}
	}
}

// administerLocal runs a server project command on the local project's database
// and returns the project's slug.
func (e *planEnv) administerLocal(action string) string {
	e.t.Helper()
	var v service.ProjectView
	e.mustJSON(&v, "project", "show")
	dbs, err := filepath.Glob(filepath.Join(e.rt.WorkDir, ".ralph", "*.db"))
	if err != nil || len(dbs) != 1 {
		e.t.Fatalf("databases = %v, %v", dbs, err)
	}
	environ := e.rt.Environ
	e.rt = withDatabase(e.rt, dbs[0])
	e.mustRun("server", "project", action, v.Slug)
	e.rt.Environ = environ
	return v.Slug
}

func (e *planEnv) wantArchived(args ...string) {
	e.t.Helper()
	_, err := e.run(args...)
	if !errors.Is(err, service.ErrArchived) || !strings.Contains(err.Error(), "an admin must unarchive it first") {
		e.t.Errorf("%v: err = %v, want the project refused as archived", args, err)
	}
}

func TestLocalCommandsOnAnArchivedProject(t *testing.T) {
	t.Parallel()
	e := newTaskEnv(t)
	e.mustRun("task", "create", "M-1", "Do it")
	srv, ping := newPingReceiver(t, 204, "")
	e.rt.Environ = []string{"PING_SECRET=s3cret", "RALPH_EMBEDDINGS__PROVIDER=none"}
	e.mustRun("webhook", "add", "alerts", srv.URL, "--secret-env", "PING_SECRET")
	src := migratetest.PoCDatabase(t, migratetest.SeedPlan)
	e.mustRun("plan", "export")
	e.administerLocal("archive")

	for _, args := range [][]string{
		{"initiative", "create", "Other"},
		{"initiative", "archive", "I-1", "--promote", "none"},
		{"milestone", "create", "I-1", "Other"},
		{"task", "create", "M-1", "Other"},
		{"task", "quick", "Other"},
		{"task", "status", "T-1", "CANCELLED"},
		{"doc", "create", "Other", "--kind", "note"},
		{"webhook", "remove", "alerts", "--yes"},
		{"webhook", "test", "alerts"},
		{"plan", "import"},
		{"plan", "rebuild"},
		{"migrate", "poc", "--from", src},
		{"migrate", "poc", "--from", src, "--dry-run"},
	} {
		e.wantArchived(args...)
	}
	ping.mu.Lock()
	requests := ping.requests
	ping.mu.Unlock()
	if requests != 0 {
		t.Errorf("%d pings sent for an archived project", requests)
	}

	for _, args := range [][]string{
		{"task", "list"}, {"task", "show", "T-1"}, {"task", "next", "M-1"}, {"status"},
		{"search", "Plan"}, {"plan", "export"}, {"project", "repo", "add", "second"},
	} {
		e.mustRun(args...)
	}
	if out := e.mustRun("project", "show"); !regexp.MustCompile(`(?m)^Archived:\s+\S+Z$`).MatchString(out) {
		t.Errorf("project show does not mark the project archived:\n%s", out)
	}

	e.administerLocal("unarchive")
	e.mustRun("task", "create", "M-1", "Other")
	if out := e.mustRun("project", "show"); strings.Contains(out, "Archived") {
		t.Errorf("project show of an active project = %q", out)
	}
}

func TestCardCommandsOnAnArchivedProject(t *testing.T) {
	t.Parallel()
	s := newSyncEnv(t)
	s.administerLocal("archive")

	for _, args := range [][]string{{"cards", "sync"}, {"cards", "reconcile", "--apply", "--created-after", "2026-01-01"}} {
		if err := s.exec(args); !errors.Is(err, service.ErrArchived) {
			t.Errorf("%v: err = %v, want ErrArchived", args, err)
		}
	}
	if calls := s.fk.Calls(); len(calls) != 0 {
		t.Errorf("the task manager was called for an archived project: %v", calls)
	}
}
