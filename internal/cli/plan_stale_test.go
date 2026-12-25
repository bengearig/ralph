package cli

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/plansync"
)

// stalePlan returns a project whose plan directory was put back to what it held
// before its last export.
func stalePlan(t *testing.T) *planEnv {
	t.Helper()
	e, _ := exportedPlan(t)
	dir := filepath.Join(e.rt.WorkDir, ".ralph", "plan")
	old := t.TempDir()
	if err := os.CopyFS(old, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	e.mustRun("task", "update", "T-1", "--title", "Newer")
	if out := e.mustRun("plan", "export"); !strings.Contains(out, "next: commit the plan files") {
		t.Errorf("output = %q", out)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(dir, os.DirFS(old)); err != nil {
		t.Fatal(err)
	}
	return e
}

func wantStaleRefusal(t *testing.T, err error, override string) {
	t.Helper()
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want one that exits 3", err)
	}
	for _, want := range []string{"older than the last sync", "the files are at export 1, the database has seen 2", "pull, or merge", override} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "plan import first") {
		t.Errorf("err advises an import: %v", err)
	}
}

func TestPlanImportStale(t *testing.T) {
	t.Parallel()
	e := stalePlan(t)
	dir := filepath.Join(e.rt.WorkDir, ".ralph", "plan")
	files := treeFiles(t, dir)

	out, err := e.run("plan", "import")
	wantStaleRefusal(t, err, "ralph plan import --allow-stale")
	if out != "" {
		t.Errorf("output = %q", out)
	}
	out, err = e.run("plan", "import", "--dry-run")
	wantStaleRefusal(t, err, "--allow-stale")
	if !strings.Contains(out, "would import") || !strings.Contains(out, "~ task T-1 Fix it: title") || strings.Contains(out, "next:") {
		t.Errorf("dry run output = %q", out)
	}
	out, err = e.run("plan", "import", "--json")
	wantStaleRefusal(t, err, "--allow-stale")
	if !strings.Contains(out, `"files": 1`) || !strings.Contains(out, `"database": 2`) {
		t.Errorf("JSON = %s", out)
	}
	if got := e.mustRun("task", "show", "T-1"); !strings.Contains(got, "Newer") {
		t.Errorf("the task was reverted: %s", got)
	}
	if !maps.Equal(files, treeFiles(t, dir)) {
		t.Error("files changed")
	}

	e.mustRun("plan", "import", "--allow-stale")
	if got := e.mustRun("task", "show", "T-1"); strings.Contains(got, "Newer") {
		t.Errorf("the files were not imported: %s", got)
	}
	// Only the counter is written, which still has to be committed.
	out = e.mustRun("plan", "export")
	if !strings.Contains(out, "(0 added, 0 changed, 0 removed, ") || !strings.HasSuffix(out, "next: commit the plan files\n") {
		t.Errorf("export output = %q", out)
	}
	var r plansync.ImportReport
	e.mustJSON(&r, "plan", "import")
	if r.Stale == nil || len(r.Stale) != 0 {
		t.Errorf("stale = %#v, want empty", r.Stale)
	}
}

func TestPlanExportStale(t *testing.T) {
	t.Parallel()
	e := stalePlan(t)
	dir := filepath.Join(e.rt.WorkDir, ".ralph", "plan")
	files := treeFiles(t, dir)

	for _, args := range [][]string{{"plan", "export"}, {"plan", "export", "--dry-run"}} {
		out, err := e.run(args...)
		wantStaleRefusal(t, err, "ralph plan export --force")
		if out != "" {
			t.Errorf("%v: output = %q", args, out)
		}
	}
	out, err := e.run("plan", "export", "--json")
	wantStaleRefusal(t, err, "--force")
	if !strings.Contains(out, `"refused": true`) || !strings.Contains(out, `"database": 2`) {
		t.Errorf("JSON = %s", out)
	}
	if !maps.Equal(files, treeFiles(t, dir)) {
		t.Error("files changed")
	}

	e.mustRun("plan", "export", "--force")
	e.mustRun("plan", "status", "--check")
	var r plansync.ExportReport
	e.mustJSON(&r, "plan", "export")
	if r.Stale == nil || len(r.Stale) != 0 {
		t.Errorf("stale = %#v, want empty", r.Stale)
	}
}

func TestPlanStatusStale(t *testing.T) {
	t.Parallel()
	e := stalePlan(t)

	out := e.mustRun("plan", "status")
	for _, want := range []string{
		"plan files in .ralph/plan: stale\n", "older than the last sync", "the files are at export 1, the database has seen 2",
		"ralph plan export --force", "ralph plan import --allow-stale", "task Fix it (tasks/",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "run: ") || strings.Contains(out, "to import") {
		t.Errorf("output advises a direction:\n%s", out)
	}
	for _, args := range [][]string{{"plan", "status", "--check"}, {"plan", "status", "--check", "--json"}} {
		_, err := e.run(args...)
		wantExitThree(t, err)
	}
	var r plansync.StatusReport
	e.mustJSON(&r, "plan", "status")
	if len(r.Stale) != 1 || r.Stale[0].Files != 1 || r.Stale[0].Database != 2 {
		t.Errorf("stale = %+v", r.Stale)
	}

	if got := e.mustRun("status"); !strings.HasSuffix(got, "\nplan: the files are older than the last sync; see ralph plan status\n") {
		t.Errorf("status = %q", got)
	}
	var v statusDetail
	e.mustJSON(&v, "status")
	if v.Plan == nil || len(v.Plan.Stale) != 1 {
		t.Errorf("plan = %+v", v.Plan)
	}
}

func TestConnectedClonePlanExportTouchesNoCounter(t *testing.T) {
	t.Parallel()
	e := connectedEnv(t)
	dir := filepath.Join(e.dir, ".ralph", "plan")
	e.ok("initiative", "create", "Widgets")
	e.ok("plan", "export")
	if _, err := os.Stat(filepath.Join(dir, "counters")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("counters written: %v", err)
	}

	kept := map[string]string{"counters/abc": "7\n", "counters/xyz": "<<<<<<< HEAD\n"}
	for rel, content := range kept {
		e.write(".ralph/plan/"+rel, content)
	}
	e.ok("initiative", "create", "Gadgets")
	e.ok("plan", "export")
	got := treeFiles(t, dir)
	maps.DeleteFunc(got, func(p, _ string) bool { return !strings.HasPrefix(p, "counters/") })
	if !maps.Equal(got, kept) {
		t.Errorf("counters = %v, want %v", got, kept)
	}
	e.noDatabase()
}
