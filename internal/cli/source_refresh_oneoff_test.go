package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/issuetracker"
)

func TestSourceRefreshOneOff(t *testing.T) {
	t.Parallel()
	e, b, fk := receiveEnv(t, issuetracker.StateOpen)
	b.clock = func() time.Time { return sourceClock }
	e.mustRun("task", "quick", "Proposed")
	e.mustRun("task", "quick", "Ready", "--description", "Old text.", "--criteria", "Works.")
	linkOneOff(t, e, "T-1", 12)
	linkOneOff(t, e, "T-2", 12)
	driftIssue(fk, 12)

	first := "T-1 owner/repo#12: description replaced with the issue's current text; the previous description is kept as a note\n"
	second := "its acceptance criteria were not changed; if they no longer fit, move it back to PROPOSED and run /ralph:articulate T-2\n"

	out, err := e.runWith(b, "source", "refresh", "T-1")
	if err != nil || out != first {
		t.Fatalf("PROPOSED refresh: %q, %v; want %q", out, err, first)
	}
	noHiddenIDs(t, "PROPOSED refresh", out)

	out, err = e.runWith(b, "source", "refresh", "T-2")
	want := strings.Replace(first, "T-1", "T-2", 1) + second
	if err != nil || out != want {
		t.Fatalf("TODO refresh: %q, %v; want %q", out, err, want)
	}
	noHiddenIDs(t, "TODO refresh", out)

	out, err = e.runWith(b, "source", "check", "T-2")
	if err != nil || out != "T-2 owner/repo#12: no drift\n" {
		t.Errorf("check after refresh: %q, %v", out, err)
	}
	show, err := e.runWith(b, "task", "show", "T-2")
	if err != nil || !strings.Contains(show, "Description before refresh from owner/repo#12 (2026-12-20):") || !strings.Contains(show, "Old text.") {
		t.Errorf("task show = %q, %v; want the previous description as a note", show, err)
	}

	out, err = e.runWith(b, "source", "refresh", "T-2", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got["task"] != "T-2" || got["number"] != float64(12) || got["repository"] != "repo" {
		t.Errorf("json = %s, want task T-2 and the source view", out)
	}
	noHiddenIDs(t, "json", out)
}

func TestSourceRefreshOneOffOfRealMilestoneRefused(t *testing.T) {
	t.Parallel()
	e, b, _ := sourceEnv(t, 12)
	e.mustRun("milestone", "create", "I-1", "Part")
	e.mustRun("task", "create", "M-1", "Real")
	_, err := e.runWith(b, "source", "refresh", "T-1")
	if err == nil || !strings.Contains(err.Error(), "T-1 is not a one-off task; use its initiative I-1") {
		t.Errorf("source refresh T-1 = %v, want the refusal naming I-1", err)
	}
}
