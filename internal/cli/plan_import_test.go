package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/plansync"
)

// importClone returns a clone rebuilt from an exported plan with one task, and
// the path of that task's file in the clone.
func importClone(t *testing.T) (*planEnv, string) {
	t.Helper()
	source, _ := exportedPlan(t)
	e := cloneWithPlan(t, source)
	e.mustRun("plan", "rebuild")
	return e, e.planFiles(".ralph/plan/tasks")[0]
}

func wantExitThree(t *testing.T, err error) {
	t.Helper()
	var exit *errs.ExitError
	if !errors.As(err, &exit) || exit.Code != 3 {
		t.Errorf("err = %v, want exit 3", err)
	}
}

func TestPlanImportCommand(t *testing.T) {
	t.Parallel()
	e, task := importClone(t)
	editFile(t, task, "title: Fix it", "title: Theirs")

	out := e.mustRun("plan", "import", "--dry-run")
	if !strings.HasPrefix(out, "would import from .ralph/plan: 0 added, 1 updated, 0 deleted, ") ||
		!strings.Contains(out, "\n~ task T-1 Theirs: title\n") || strings.Contains(out, "next:") {
		t.Errorf("dry run output = %q", out)
	}
	var r plansync.ImportReport
	e.mustJSON(&r, "plan", "import", "--dry-run")
	if !r.DryRun || len(r.Changes) != 1 {
		t.Errorf("dry run report = %+v", r)
	}

	out = e.mustRun("plan", "import")
	if !strings.HasPrefix(out, "imported from .ralph/plan: 0 added, 1 updated, ") || strings.Contains(out, "next:") {
		t.Errorf("output = %q", out)
	}
	e.mustJSON(&r, "plan", "import")
	if r.DryRun || r.Dir == "" || len(r.Changes) != 0 || r.Conflicts == nil || r.Unchanged == 0 {
		t.Errorf("report = %+v", r)
	}

	e.mustRun("initiative", "create", "Only here")
	editFile(t, task, "title: Theirs", "title: Again")
	out = e.mustRun("plan", "import")
	if !strings.HasSuffix(out, "next: ralph plan export, to publish the merged plan\n") {
		t.Errorf("output lacks the next step: %q", out)
	}
}

func TestPlanImportConflictExitCodeAndNextSteps(t *testing.T) {
	t.Parallel()
	e, task := importClone(t)
	editFile(t, task, "title: Fix it", "title: Theirs")
	e.mustRun("task", "update", "T-1", "--title", "Ours")

	out, err := e.run("plan", "import")
	wantExitThree(t, err)
	for _, want := range []string{
		"1 conflict\n", "! task T-1 Ours: title (changed on both sides)\n", "local: Ours\n", "incoming: Theirs\n",
		"settle: ralph plan import --take theirs|ours T-1\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "next:") {
		t.Errorf("output offers an export: %q", out)
	}

	out, err = e.run("plan", "import", "--json")
	wantExitThree(t, err)
	var r plansync.ImportReport
	if jsonErr := json.Unmarshal([]byte(out), &r); jsonErr != nil || len(r.Conflicts) != 1 {
		t.Errorf("report = %+v (%v)", r, jsonErr)
	}

	out = e.mustRun("plan", "import", "--all", "ours")
	if !strings.HasSuffix(out, "next: ralph plan export, to publish the merged plan\n") {
		t.Errorf("output = %q", out)
	}
	e.mustRun("plan", "export")
}

func TestPlanImportTakeFlags(t *testing.T) {
	t.Parallel()
	source := newPlanEnv(t)
	source.seedPlan()
	source.mustRun("task", "quick", "Other", "--description", "d", "--criteria", "c")
	source.mustRun("plan", "export")
	e := cloneWithPlan(t, source)
	e.mustRun("plan", "rebuild")
	e.mustRun("task", "update", "T-1", "--title", "Ours one")
	e.mustRun("task", "update", "T-2", "--title", "Ours two")
	source.mustRun("task", "update", "T-1", "--title", "Theirs one")
	source.mustRun("task", "update", "T-2", "--title", "Theirs two")
	source.mustRun("plan", "export")
	from := filepath.Join(source.rt.WorkDir, ".ralph", "plan", "tasks")
	for _, p := range e.planFiles(".ralph/plan/tasks") {
		copyFile(t, filepath.Join(from, filepath.Base(p)), p)
	}

	for _, args := range [][]string{
		{"--take", "theirs"},
		{"--take", "mine", "T-1"},
		{"T-1"},
		{"--take", "theirs", "T-1", "T-2"},
		{"--all", "mine"},
	} {
		if _, err := e.run(append([]string{"plan", "import"}, args...)...); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}

	e.mustRun("plan", "import", "--take", "theirs", "T-1", "--take", "ours", "T-2")
	for id, title := range map[string]string{"T-1": "Theirs one", "T-2": "Ours two"} {
		if out := e.mustRun("task", "show", id); !strings.Contains(out, title) {
			t.Errorf("%s = %q, want %q", id, out, title)
		}
	}
}

func TestPlanImportMissingDirectoryMessage(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	out, err := e.run("plan", "import")
	if err == nil || out != "" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	for _, want := range []string{"ralph plan export", "clone that has the plan", "ralph plan rebuild", "database is empty"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o644); err != nil {
		t.Fatal(err)
	}
}
