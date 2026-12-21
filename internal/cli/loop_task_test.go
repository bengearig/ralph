package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

var hiddenIDs = regexp.MustCompile(`\b[MI]-\d+\b`)

// oneOff creates a TODO one-off and points the fake harness at it.
func (e *loopEnv) oneOff(title string) string {
	e.t.Helper()
	var v service.TaskView
	e.mustJSON(&v, "task", "quick", title, "--description", "do it", "--criteria", "it is done")
	e.fake.task = v.ID
	return v.ID
}

func (e *loopEnv) noHiddenIDs(what, s string) {
	e.t.Helper()
	if m := hiddenIDs.FindString(s); m != "" {
		e.t.Errorf("%s has %s:\n%s", what, m, s)
	}
}

func TestLoopTaskFlag(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 0)
	id := e.oneOff("Fix login")

	out, err := e.loop("--task", id)
	if err != nil {
		t.Fatalf("loop: %v\n%s", err, e.errOut)
	}
	mustContain(t, out, id+": completed after 1 iteration(s); 1 done, 1 commit(s)")
	e.noHiddenIDs("output", out)
	e.noHiddenIDs("error stream", e.errOut.String())

	var task service.TaskView
	e.mustJSON(&task, "task", "show", id)
	if task.Status != "DONE" || task.Commit == "" {
		t.Errorf("task = %+v", task)
	}
	mustContain(t, e.git("show", "-s", "--format=%B", task.Commit), "Ralph-Task: "+id)
	if branch := e.git("branch", "--list", "ralph/t-1-fix-login"); branch == "" {
		t.Errorf("branch missing; branches:\n%s", e.git("branch", "--list"))
	}
	if _, err := os.Stat(filepath.Join(e.runsDir(), id)); err != nil {
		t.Errorf("run directory: %v", err)
	}
	e.assertClean()
}

func TestLoopTaskDryRun(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 0)
	id := e.oneOff("Fix login")

	out, err := e.loop("--task", id, "--dry-run", "--show-prompt")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "task:", id, "Fix login", "branch:", "ralph/t-1-fix-login", "(from main)",
		"One-off task "+id+": Fix login")
	for _, bad := range []string{"milestone:", "initiative:", "milestone_get"} {
		if strings.Contains(out, bad) {
			t.Errorf("dry run has %q:\n%s", bad, out)
		}
	}
	e.noHiddenIDs("dry run", out)
	e.noHiddenIDs("error stream", e.errOut.String())
	if e.fake.calls.Load() != 0 {
		t.Error("a session ran")
	}

	out, err = e.loop("--task", id, "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	e.noHiddenIDs("JSON plan", out)
	var plan loop.Plan
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatal(err)
	}
	if !plan.OneOff || plan.Milestone.ID != id || plan.Initiative.ID != id || len(plan.Tasks) != 1 {
		t.Errorf("plan = %+v", plan)
	}
	e.assertClean()
}

func TestLoopTaskExclusiveWithMilestone(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	id := e.oneOff("Fix login")
	if _, err := e.loop("--task", id, "--milestone", "M-1"); err == nil || !strings.Contains(err.Error(), "milestone") || !strings.Contains(err.Error(), "task") {
		t.Errorf("err = %v, want an exclusive-flags error", err)
	}
	if _, err := e.loop(); err == nil || !strings.Contains(err.Error(), "task") {
		t.Errorf("no flag: err = %v, want the required-flags error to name --task", err)
	}
	if e.fake.calls.Load() != 0 {
		t.Error("a session ran")
	}
}

func TestLoopTaskExclusiveWithInitiative(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	id := e.oneOff("Fix login")
	if _, err := e.loop("--task", id, "--initiative", "I-1"); err == nil || !strings.Contains(err.Error(), "initiative") || !strings.Contains(err.Error(), "task") {
		t.Errorf("err = %v, want an exclusive-flags error", err)
	}
	if e.fake.calls.Load() != 0 {
		t.Error("a session ran")
	}
}

func TestLoopTaskOfRealMilestoneRefused(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	_, err := e.loop("--task", "T-1")
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "M-1") {
		t.Fatalf("err = %v, want ErrInvalid naming M-1", err)
	}
	if e.fake.calls.Load() != 0 {
		t.Error("a session ran")
	}
	e.assertClean()
}

func TestLoopTaskNothingToLoop(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 0)
	e.mustRun("task", "quick", "Later")

	_, err := e.loop("--task", "T-1")
	if !errors.Is(err, loop.ErrNothingToLoop) || !strings.Contains(err.Error(), "T-1") {
		t.Fatalf("err = %v, want ErrNothingToLoop naming T-1", err)
	}
	e.noHiddenIDs("error", err.Error())
	e.noHiddenIDs("error stream", e.errOut.String())

	out, err := e.loop("--task", "T-1", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, loop.ErrNothingToLoop.Error(), "T-1")
	e.noHiddenIDs("dry run", out)
}

func TestLoopTaskHiddenMilestoneIDIsNotFound(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 0)
	e.oneOff("Fix login")
	w, _, err := openTestApp(t, e.planEnv).work(t.Context(), "", "T-1")
	if err != nil {
		t.Fatal(err)
	}
	hidden := domain.FormatID(domain.KindMilestone, w.MilestoneID)

	for _, extra := range [][]string{nil, {"--dry-run"}} {
		_, err := e.loop(append([]string{"--milestone", hidden}, extra...)...)
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("--milestone %s %v: err = %v, want ErrNotFound", hidden, extra, err)
		}
	}
	if e.fake.calls.Load() != 0 {
		t.Error("a session ran")
	}
}
