package cli

import (
	"regexp"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/service"
)

func TestTaskConvert(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("task", "quick", "Fix it")

	out := e.mustRun("task", "convert", "T-1")
	for _, want := range []string{"ID:", "T-1", "Fix it", "Initiative: I-1 Fix it", "Milestone: M-1 Fix it",
		"Rename: ralph initiative update I-1 --title ..., ralph milestone update M-1 --title ...; " +
			"add work: ralph milestone create I-1 <title>."} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.HasSuffix(out, "<title>.\n") {
		t.Errorf("output does not end with the next steps:\n%s", out)
	}
	if got := e.mustRun("initiative", "list"); !strings.Contains(got, "I-1") {
		t.Errorf("initiative list = %q", got)
	}
	if got := e.mustRun("milestone", "list"); !strings.Contains(got, "M-1") {
		t.Errorf("milestone list = %q", got)
	}
	show := e.mustRun("task", "show", "T-1")
	if !regexp.MustCompile(`(?m)^Milestone:\s+M-1$`).MatchString(show) || oneOffLine.MatchString(show) {
		t.Errorf("task show = %q", show)
	}
}

func TestTaskConvertJSON(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("task", "quick", "Fix it")

	var v struct {
		Task       service.TaskView       `json:"task"`
		Initiative service.InitiativeView `json:"initiative"`
		Milestone  service.MilestoneView  `json:"milestone"`
	}
	e.mustJSON(&v, "task", "convert", "T-1")
	if v.Task.ID != "T-1" || v.Task.OneOff || v.Initiative.ID != "I-1" || v.Milestone.ID != "M-1" {
		t.Errorf("views = %+v", v)
	}
}

func TestTaskConvertNotAOneOff(t *testing.T) {
	t.Parallel()
	e := newTaskEnv(t)
	e.mustRun("task", "create", "M-1", "Normal")

	_, err := e.run("task", "convert", "T-1")
	requireExitOne(t, err)
	if !strings.Contains(err.Error(), "not a one-off") {
		t.Errorf("err = %v", err)
	}
}

func TestTaskConvertTwice(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("task", "quick", "Fix it")
	e.mustRun("task", "convert", "T-1")

	_, err := e.run("task", "convert", "T-1")
	requireExitOne(t, err)
	if !strings.Contains(err.Error(), "not a one-off") {
		t.Errorf("err = %v", err)
	}
}

func TestTaskConvertUnknownTask(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)

	_, err := e.run("task", "convert", "T-9")
	requireExitOne(t, err)
}

func TestTaskConvertThenAddMilestone(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("task", "quick", "Fix it")
	e.mustRun("task", "convert", "T-1")

	out := e.mustRun("milestone", "create", "I-1", "More")
	if !strings.Contains(out, "M-2") {
		t.Errorf("milestone create = %q", out)
	}
	if got := e.mustRun("status"); !strings.Contains(got, "I-1") {
		t.Errorf("status = %q", got)
	}
}
