package cli

import (
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/service"
)

func TestTaskListShowsOneOffsApart(t *testing.T) {
	t.Parallel()
	e := newTaskEnv(t)
	e.mustRun("task", "create", "M-1", "Regular")
	e.mustRun("task", "quick", "Fix it")
	e.mustRun("task", "quick", "Fix more")

	out := e.mustRun("task", "list")
	if !strings.Contains(out, "\n\nOne-off tasks\n") {
		t.Fatalf("output lacks the blank line and heading:\n%s", out)
	}
	regular, oneOff, _ := strings.Cut(out, "\nOne-off tasks\n")
	if strings.Contains(regular, "Fix") || !strings.Contains(regular, "Regular") || !strings.HasSuffix(regular, "\n") {
		t.Errorf("regular table = %q", regular)
	}
	lines := strings.Split(strings.TrimRight(oneOff, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("one-off table = %q, want a header and two rows", oneOff)
	}
	if got := strings.Fields(lines[0]); strings.Join(got, " ") != "ID STATUS TITLE" {
		t.Errorf("one-off header = %q", lines[0])
	}
	for i, want := range [][]string{{"T-2", "PROPOSED", "Fix", "it"}, {"T-3", "PROPOSED", "Fix", "more"}} {
		if got := strings.Fields(lines[i+1]); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("one-off row %d = %q, want %q", i, got, want)
		}
	}
}

func TestTaskListOnlyOneOffs(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("task", "quick", "Fix it")

	out := e.mustRun("task", "list")
	if !strings.HasPrefix(out, "One-off tasks\nID") || strings.Contains(out, "MILESTONE") {
		t.Errorf("output = %q, want only the heading and its table", out)
	}
}

func TestTaskListWithoutOneOffsIsUnchanged(t *testing.T) {
	t.Parallel()
	e := newTaskEnv(t)
	if out := e.mustRun("task", "list"); out != "" && strings.Contains(out, "One-off") {
		t.Errorf("empty output = %q", out)
	}
	e.mustRun("task", "create", "M-1", "Regular")
	out := e.mustRun("task", "list")
	var b strings.Builder
	var views []service.TaskView
	e.mustJSON(&views, "task", "list")
	if err := writeTaskTable(&b, views, false); err != nil {
		t.Fatal(err)
	}
	if out != b.String() || strings.Contains(out, "One-off") {
		t.Errorf("output = %q, want %q", out, b.String())
	}
}

func TestTaskListJSONStaysFlat(t *testing.T) {
	t.Parallel()
	e := newTaskEnv(t)
	e.mustRun("task", "create", "M-1", "Regular")
	e.mustRun("task", "quick", "Fix it")

	var views []service.TaskView
	e.mustJSON(&views, "task", "list")
	if len(views) != 2 || views[0].OneOff || !views[1].OneOff {
		t.Errorf("views = %+v, want a regular task then a one-off", views)
	}
}

func TestStatusShowsOneOffTasks(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Alpha")
	e.mustRun("task", "quick", "Fix it", "--description", "d", "--criteria", "c")
	e.mustRun("task", "quick", "Later")

	out := e.mustRun("status")
	want := "I-1 Alpha  (0 tasks)\n  documents: 0\n\nOne-off tasks\n  T-1 [TODO] Fix it\n  T-2 [PROPOSED] Later\n"
	if out != want {
		t.Errorf("status = %q, want %q", out, want)
	}
}

func TestStatusOnlyOneOffs(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("task", "quick", "Later")

	out := e.mustRun("status")
	if want := "One-off tasks\n  T-1 [PROPOSED] Later\n"; out != want {
		t.Errorf("status = %q, want %q", out, want)
	}
}

func TestStatusInitiativeFilterHasNoOneOffs(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Alpha")
	e.mustRun("task", "quick", "Later")

	if out := e.mustRun("status", "--initiative", "I-1"); strings.Contains(out, "One-off") {
		t.Errorf("status = %q, want no one-off section", out)
	}
	var v statusDetail
	e.mustJSON(&v, "status", "--initiative", "I-1")
	if len(v.OneOffTasks) != 0 {
		t.Errorf("one_off_tasks = %+v, want none", v.OneOffTasks)
	}
}

func TestStatusJSONHasOneOffTasks(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	if out := e.mustRun("status", "--json"); !strings.Contains(out, `"one_off_tasks": []`) && !strings.Contains(out, `"one_off_tasks":[]`) {
		t.Errorf("empty status = %q, want an empty one_off_tasks array", out)
	}
	e.mustRun("task", "quick", "Later")
	var v statusDetail
	e.mustJSON(&v, "status")
	if len(v.OneOffTasks) != 1 || v.OneOffTasks[0].ID != "T-1" || !v.OneOffTasks[0].OneOff {
		t.Errorf("one_off_tasks = %+v", v.OneOffTasks)
	}
}
