package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/names"
)

type initiativeDryRun struct {
	Initiative string `json:"initiative"`
	Entries    []struct {
		Milestone   string `json:"milestone"`
		Status      string `json:"status"`
		Disposition string `json:"disposition"`
	} `json:"entries"`
	Next struct {
		Action    string `json:"action"`
		Milestone string `json:"milestone"`
		Reason    string `json:"reason"`
		Fix       string `json:"fix"`
	} `json:"next"`
}

// addMilestone creates a milestone with one TODO task and returns its ID.
func (e *loopEnv) addMilestone(title string, dependsOn ...string) string {
	e.t.Helper()
	args := []string{"milestone", "create", "I-1", title}
	for _, d := range dependsOn {
		args = append(args, "--depends-on", d)
	}
	var v struct {
		ID string `json:"id"`
	}
	e.mustJSON(&v, append(args, "--json")...)
	e.addTask(v.ID, "task of "+title)
	return v.ID
}

// merge merges a milestone's branch into main as a person would.
func (e *loopEnv) merge(milestone string) {
	e.t.Helper()
	e.git("merge", "-q", "--no-ff", "-m", "merge "+milestone, e.milestone(milestone).Branch)
}

func TestLoopInitiativeDryRun(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	e.addMilestone("Second", "M-1")
	before := e.mustRun("task", "list", "--json")

	out, err := e.loop("--initiative", "I-1", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "ID", "STATUS", "DISPOSITION", "REASON", "M-1", "ready", "M-2", "waiting",
		"M-2 depends on M-1", "next: run M-1\n")

	out, err = e.loop("--initiative", "I-1", "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res initiativeDryRun
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("JSON %q: %v", out, err)
	}
	if res.Initiative != "I-1" || len(res.Entries) != 2 || res.Entries[0].Disposition != "ready" ||
		res.Entries[1].Disposition != "waiting" || res.Next.Action != "run" || res.Next.Milestone != "M-1" {
		t.Errorf("JSON = %+v", res)
	}

	e.advanceRemote()
	if _, err := e.loop("--initiative", "I-1", "--dry-run"); err != nil {
		t.Fatalf("stale base dry run: %v", err)
	}
	mustContain(t, e.errOut.String(), "would refuse")

	if e.fake.calls.Load() != 0 {
		t.Error("a session ran")
	}
	e.assertClean()
	if after := e.mustRun("task", "list", "--json"); after != before {
		t.Errorf("statuses changed:\n%s\n%s", before, after)
	}
}

func TestLoopInitiativeRunsOneMilestone(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	e.addMilestone("Second", "M-1")

	out, err := e.loop("--initiative", "I-1")
	if err != nil {
		t.Fatalf("first run: %v\n%s", err, e.errOut)
	}
	mustContain(t, out, "M-1: completed after 1 iteration(s)",
		"M-1 is DONE; review it, then merge it and run "+names.Binary+" loop --initiative I-1 again for the next one")
	if e.fake.calls.Load() != 1 {
		t.Errorf("sessions = %d, want 1", e.fake.calls.Load())
	}

	out, err = e.loop("--initiative", "I-1")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("second run: err = %v", err)
	}
	mustContain(t, out, "stopped at M-1: needs a merge; "+names.Binary+" milestone merge M-1")
	mustContain(t, err.Error(), "stopped at M-1: needs a merge")
	if e.fake.calls.Load() != 1 {
		t.Errorf("sessions = %d, want 1", e.fake.calls.Load())
	}

	e.merge("M-1")
	e.fake.milestone = "M-2"
	out, err = e.loop("--initiative", "I-1")
	if err != nil {
		t.Fatalf("third run: %v\n%s", err, e.errOut)
	}
	mustContain(t, out, "M-2: completed", "M-2 is DONE; review it")
	if e.fake.calls.Load() != 2 {
		t.Errorf("sessions = %d, want 2", e.fake.calls.Load())
	}

	e.merge("M-2")
	out, err = e.loop("--initiative", "I-1")
	if err != nil || out != "initiative I-1 is complete: every milestone is merged or cancelled\n" {
		t.Errorf("fourth run: err = %v, out = %q", err, out)
	}
	if e.fake.calls.Load() != 2 {
		t.Errorf("sessions = %d, want 2", e.fake.calls.Load())
	}
}

func TestLoopInitiativeStopsAtBlockedMilestone(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	e.mustRun("task", "status", "T-1", "IN_PROGRESS")
	e.mustRun("task", "status", "T-1", "BLOCKED", "--reason", "stuck")
	e.addMilestone("Second")

	out, err := e.loop("--initiative", "I-1")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v", err)
	}
	want := "stopped at M-1: has BLOCKED tasks; unblock them, then rerun"
	mustContain(t, out, want)
	mustContain(t, err.Error(), want)
	if e.fake.calls.Load() != 0 {
		t.Error("a session ran")
	}

	out, err = e.loop("--initiative", "I-1", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "next: stop at M-1: has BLOCKED tasks; unblock them, then rerun")
}

func TestLoopInitiativeStopsAtNotReadyMilestone(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 0)
	e.addMilestone("Second")

	out, err := e.loop("--initiative", "I-1")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v", err)
	}
	mustContain(t, out, "stopped at M-1: has no TODO tasks; /"+names.CommandNamespace+":articulate M-1")
	if e.fake.calls.Load() != 0 {
		t.Error("a session ran")
	}
}

func TestLoopInitiativeForce(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	e.addMilestone("Second")
	e.mustRun("milestone", "update", "M-1", "--depends-on", "M-2")

	out, err := e.loop("--initiative", "I-1")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v", err)
	}
	mustContain(t, out, "stopped at M-1: M-1 depends on M-2")
	if e.fake.calls.Load() != 0 {
		t.Error("a session ran")
	}

	out, err = e.loop("--initiative", "I-1", "--force")
	if err != nil {
		t.Fatalf("--force: %v\n%s", err, e.errOut)
	}
	mustContain(t, out, "M-1 is DONE; review it")
	if e.fake.calls.Load() != 1 {
		t.Errorf("sessions = %d, want 1", e.fake.calls.Load())
	}
}

func TestLoopInitiativeFlags(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	_, err := e.run("loop")
	if err == nil || !strings.Contains(err.Error(), "milestone") || !strings.Contains(err.Error(), "initiative") {
		t.Errorf("neither flag: err = %v", err)
	}
	_, err = e.run("loop", "--milestone", "M-1", "--initiative", "I-1")
	if err == nil || !strings.Contains(err.Error(), "none of the others can be") {
		t.Errorf("both flags: err = %v", err)
	}
	_, err = e.run("loop", "--initiative", "M-1")
	if err == nil {
		t.Fatal("a milestone ID was accepted as an initiative")
	}
	mustContain(t, err.Error(), "--initiative", "M-1")
}
