package cli

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/service"
)

// dependentOnDone returns a merge env with M-2 depending on M-1, which is
// DONE on a branch not yet merged into main.
func dependentOnDone(t *testing.T) *mergeEnv {
	t.Helper()
	e := newMergeEnv(t)
	e.mustRun("milestone", "create", "I-1", "Next", "--depends-on", "M-1")
	return e
}

func lineWith(out, key string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, key) {
			return l
		}
	}
	return ""
}

func TestMilestoneShowWaitingOn(t *testing.T) {
	t.Parallel()
	e := dependentOnDone(t)

	var shown struct {
		WaitingOn []loop.DependencyFinding `json:"waiting_on"`
	}
	e.mustJSON(&shown, "milestone", "show", "M-2")
	if len(shown.WaitingOn) != 1 {
		t.Fatalf("waiting_on = %+v", shown.WaitingOn)
	}
	if f := shown.WaitingOn[0]; f.ID != "M-1" || f.Satisfied || f.Reason == "" || f.Fix == "" {
		t.Errorf("finding = %+v", f)
	}
	if l := lineWith(e.mustRun("milestone", "show", "M-2"), "Depends on"); !strings.Contains(l, "M-1 (waiting:") {
		t.Errorf("text line = %q", l)
	}

	e.git("merge", "--quiet", "--ff-only", e.branch)
	out := e.mustRun("milestone", "show", "M-2", "--json")
	if strings.Contains(out, "waiting_on") {
		t.Errorf("merged dependency still waiting: %s", out)
	}
	if l := lineWith(e.mustRun("milestone", "show", "M-2"), "Depends on"); !strings.Contains(l, "M-1 (merged)") {
		t.Errorf("text line = %q", l)
	}

	e.mustRun("milestone", "create", "I-1", "Dropped")
	e.mustRun("task", "create", "M-3", "gone", "--description", "d", "--criteria", "c")
	e.mustRun("task", "status", "T-2", "CANCELLED", "--reason", "no")
	e.mustRun("milestone", "create", "I-1", "After", "--depends-on", "M-3")
	if l := lineWith(e.mustRun("milestone", "show", "M-4"), "Depends on"); !strings.Contains(l, "M-3 (cancelled)") {
		t.Errorf("cancelled line = %q", l)
	}
	if out := e.mustRun("milestone", "show", "M-4", "--json"); strings.Contains(out, "waiting_on") {
		t.Errorf("cancelled dependency is waiting: %s", out)
	}
}

func TestMilestoneShowWaitingOnSkipped(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Plan")
	e.mustRun("milestone", "create", "I-1", "One")
	e.mustRun("milestone", "create", "I-1", "Two", "--depends-on", "M-1")

	if out := e.mustRun("milestone", "show", "M-2", "--json"); strings.Contains(out, "waiting_on") {
		t.Errorf("waiting_on present: %s", out)
	}
	if l := lineWith(e.mustRun("milestone", "show", "M-2"), "Depends on"); !strings.HasSuffix(l, "Depends on:  M-1") {
		t.Errorf("text line = %q", l)
	}
}

func TestStatusWaitingOn(t *testing.T) {
	t.Parallel()
	e := dependentOnDone(t)

	var st struct {
		Initiatives []struct {
			Milestones []map[string]any `json:"milestones"`
		} `json:"initiatives"`
	}
	out := e.mustRun("status", "--json")
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	for _, m := range st.Initiatives[0].Milestones {
		got[m["id"].(string)] = m["waiting_on"]
	}
	if w, _ := got["M-2"].([]any); len(w) != 1 || w[0] != "M-1" {
		t.Errorf("M-2 waiting_on = %v", got["M-2"])
	}
	if w, ok := got["M-1"]; ok && w != nil {
		t.Errorf("M-1 waiting_on = %v", w)
	}
	if l := lineWith(e.mustRun("status"), "M-2 ["); !strings.Contains(l, "waiting on M-1") {
		t.Errorf("status line = %q", l)
	}
	if l := lineWith(e.mustRun("status"), "M-1 ["); strings.Contains(l, "waiting on") {
		t.Errorf("M-1 line = %q", l)
	}
}

func TestWaitingOnCachesChecks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	rt, _, _ := testRuntime(t)
	a := &app{rt: rt, cfg: &config.Config{}, projectDir: dir}
	w := a.newWaitingChecker()
	var calls atomic.Int32
	w.check = func(_ context.Context, _ application.Application, _ *config.Config, _ string, _ service.MilestoneView, id int64) (loop.DependencyFinding, error) {
		calls.Add(1)
		return loop.DependencyFinding{ID: "M-1", State: loop.DependencyNotMerged, Reason: "r", Fix: "f"}, nil
	}
	for _, id := range []string{"M-2", "M-3", "M-4"} {
		m := service.MilestoneView{ID: id, Status: "TODO", DependsOn: []string{"M-1"}}
		if fs := w.findings(context.Background(), m); len(fs) != 1 || fs[0].ID != "M-1" {
			t.Fatalf("%s findings = %+v", id, fs)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("checks = %d, want 1", n)
	}
}

func TestWaitingOnInitiativeBranch(t *testing.T) {
	t.Parallel()
	e := dependentOnDone(t)
	const branch = "ralph/initiative/plan"
	tip := e.git("rev-parse", e.branch)
	e.git("branch", branch, tip)
	g := domain.InitiativeGit{Branch: branch, BaseCommit: e.git("rev-parse", "main")}
	if err := e.service().RecordInitiativeGit(t.Context(), 1, g); err != nil {
		t.Fatal(err)
	}
	e.mustRun("initiative", "create", "Other")
	e.mustRun("milestone", "create", "I-2", "Elsewhere", "--depends-on", "M-1")

	out := e.mustRun("status")
	if l := lineWith(out, "M-2 ["); strings.Contains(l, "waiting on") {
		t.Errorf("same initiative line = %q", l)
	}
	if l := lineWith(out, "M-3 ["); !strings.Contains(l, "waiting on M-1") {
		t.Errorf("other initiative line = %q", l)
	}
	if l := lineWith(e.mustRun("milestone", "show", "M-3"), "Depends on"); !strings.Contains(l, "is on branch "+branch+" and not yet in main") {
		t.Errorf("show line = %q", l)
	}
}

func TestLoopInitiativeCompleteNamesBranch(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	const branch = "ralph/initiative/plan"
	e.git("branch", branch, e.branch)
	g := domain.InitiativeGit{Branch: branch, BaseCommit: e.git("rev-parse", "main")}
	if err := e.service().RecordInitiativeGit(t.Context(), 1, g); err != nil {
		t.Fatal(err)
	}
	out, err := e.loop("--initiative", "I-1")
	want := "initiative I-1 is complete: every milestone is merged or cancelled; the work is on branch " + branch + "; next: ralph pr create --initiative I-1\n"
	if err != nil || out != want {
		t.Errorf("err = %v, out = %q", err, out)
	}
}
