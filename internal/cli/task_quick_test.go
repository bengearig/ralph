package cli

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/service"
)

var oneOffLine = regexp.MustCompile(`(?m)^One-off:\s+yes$`)

// requireExitOne fails unless err ends the process with exit code 1: a plain
// error that wraps none of the sentinels that choose another code.
func requireExitOne(t *testing.T, err error) {
	t.Helper()
	var ee *errs.ExitError
	switch {
	case err == nil:
		t.Fatal("want an error, got none")
	case errors.As(err, &ee), errors.Is(err, errs.ErrNotImplemented),
		errors.Is(err, errs.ErrNeedsHuman), errors.Is(err, errs.ErrInterrupted):
		t.Fatalf("error %v does not exit with code 1", err)
	}
}

func TestTaskQuickTodo(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)

	out := e.mustRun("task", "quick", "Fix it", "--description", "d", "--criteria", "c")
	if !oneOffLine.MatchString(out) {
		t.Errorf("output %q lacks the One-off line", out)
	}
	for _, want := range []string{"T-1", "TODO"} {
		if !strings.Contains(out, want) {
			t.Errorf("output %q lacks %q", out, want)
		}
	}
	if strings.Contains(out, "Milestone") {
		t.Errorf("output %q has a Milestone line", out)
	}

	out = e.mustRun("task", "quick", "Fix more", "--description", "d", "--criteria", "c", "--json")
	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if raw["one_off"] != true || raw["status"] != "TODO" {
		t.Errorf("json = %v", raw)
	}
	if _, ok := raw["milestone_id"]; ok {
		t.Errorf("json has milestone_id: %v", raw)
	}
}

func TestTaskQuickProposed(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)

	var v service.TaskView
	e.mustJSON(&v, "task", "quick", "Later")
	if v.ID != "T-1" || v.Status != "PROPOSED" || !v.OneOff || v.MilestoneID != "" {
		t.Errorf("created = %+v", v)
	}
}

func TestTaskQuickOneFlagRefused(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)

	for _, flag := range []string{"--description", "--criteria"} {
		_, err := e.run("task", "quick", "Half", flag, "x")
		requireExitOne(t, err)
		if !strings.Contains(err.Error(), "both") {
			t.Errorf("%s: error %q does not say both or neither", flag, err)
		}
	}
}

func TestTaskQuickBlankTitle(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)

	_, err := e.run("task", "quick", "   ")
	requireExitOne(t, err)
	if !strings.Contains(err.Error(), "title") {
		t.Errorf("error %q does not name the title", err)
	}
}

func TestTaskQuickLeavesNoVisibleParents(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	emptyInitiatives := e.mustRun("initiative", "list")
	emptyMilestones := e.mustRun("milestone", "list")

	e.mustRun("task", "quick", "Fix it", "--description", "d", "--criteria", "c")

	if out := e.mustRun("initiative", "list"); out != emptyInitiatives {
		t.Errorf("initiative list = %q, want %q", out, emptyInitiatives)
	}
	if out := e.mustRun("milestone", "list"); out != emptyMilestones {
		t.Errorf("milestone list = %q, want %q", out, emptyMilestones)
	}
	var st service.StatusView
	e.mustJSON(&st, "status")
	if len(st.Initiatives) != 0 {
		t.Errorf("status initiatives = %+v", st.Initiatives)
	}
}

func TestTaskQuickThenTaskShowAndStatus(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("task", "quick", "Fix it", "--description", "d", "--criteria", "c")

	out := e.mustRun("task", "show", "T-1")
	if !oneOffLine.MatchString(out) || strings.Contains(out, "Milestone") {
		t.Errorf("show output = %q", out)
	}
	var v service.TaskView
	e.mustJSON(&v, "task", "status", "T-1", "CANCELLED")
	if v.Status != "CANCELLED" {
		t.Errorf("status = %+v", v)
	}
}
