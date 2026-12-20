package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/service"
)

var sourceClock = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

func sourceRef(n int) issuetracker.Ref {
	return issuetracker.Ref{Provider: "fake", Namespace: "owner", Repository: "repo", Number: n}
}

// sourceEnv is a project with one initiative per issue number, each received
// from the fake tracker, and a fixed clock.
func sourceEnv(t *testing.T, numbers ...int) (*planEnv, *builder, *fake.Tracker) {
	t.Helper()
	e, b, fk := receiveEnv(t, issuetracker.StateOpen)
	b.clock = func() time.Time { return sourceClock }
	for _, n := range numbers {
		if n != 12 {
			fk.Set(sourceRef(n), receiveIssue(issuetracker.StateOpen))
		}
		if _, err := e.runWith(b, "receive", "--issue", sourceRef(n).String(), "--no-session"); err != nil {
			t.Fatalf("receive #%d: %v", n, err)
		}
	}
	return e, b, fk
}

func driftIssue(fk *fake.Tracker, n int) {
	issue := receiveIssue(issuetracker.StateOpen)
	issue.Body = "Changed."
	fk.Set(sourceRef(n), issue)
}

func exitCode(t *testing.T, err error) int {
	t.Helper()
	var ee *errs.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("error = %v, want an exit error", err)
	}
	return ee.Code
}

func TestSourceCheckOne(t *testing.T) {
	t.Parallel()
	e, b, fk := sourceEnv(t, 12)

	out, err := e.runWith(b, "source", "check", "I-1")
	if err != nil || out != "I-1 owner/repo#12: no drift\n" {
		t.Fatalf("no drift: %q, %v", out, err)
	}
	driftIssue(fk, 12)
	out, err = e.runWith(b, "source", "check", "I-1")
	want := "I-1 owner/repo#12: drift flagged (since 2026-12-20T10:00:00Z); accept it with `source accept I-1` or take the new text with `source refresh I-1`\n"
	if err != nil || out != want {
		t.Fatalf("flagged: %q, %v; want %q", out, err, want)
	}
	out, err = e.runWith(b, "source", "check", "I-1")
	if err != nil || out != "I-1 owner/repo#12: drift still flagged since 2026-12-20T10:00:00Z\n" {
		t.Fatalf("still flagged: %q, %v", out, err)
	}
	fk.Set(sourceRef(12), receiveIssue(issuetracker.StateOpen))
	out, err = e.runWith(b, "source", "check", "I-1")
	if err != nil || out != "I-1 owner/repo#12: drift cleared, the issue matches again\n" {
		t.Fatalf("cleared: %q, %v", out, err)
	}
}

func TestSourceCheckOneFailureIsAnError(t *testing.T) {
	t.Parallel()
	e, b, fk := sourceEnv(t, 12)
	fk.SetReadError(sourceRef(12), errors.New("tracker down"))
	if _, err := e.runWith(b, "source", "check", "I-1"); err == nil || !strings.Contains(err.Error(), "tracker down") {
		t.Fatalf("error = %v, want the tracker error", err)
	}
	e2 := newProjectEnv(t, "processor:\n  auto: false\n")
	b2 := newBuilder(e2.rt)
	b2.tracker = fake.New()
	e2.mustRun("initiative", "create", "Plain")
	if _, err := e2.runWith(b2, "source", "check", "I-1"); err == nil || !strings.Contains(err.Error(), "has no source") {
		t.Fatalf("error = %v, want no source", err)
	}
}

func TestSourceCheckAll(t *testing.T) {
	t.Parallel()
	e, b, fk := sourceEnv(t, 12, 13, 14, 15)
	e.mustRun("initiative", "archive", "I-4", "--promote", "none")
	driftIssue(fk, 13)
	fk.SetReadError(sourceRef(14), errors.New("tracker down"))

	out, err := e.runWith(b, "source", "check")
	if code := exitCode(t, err); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	want := "I-1 owner/repo#12: no drift\n" +
		"I-2 owner/repo#13: drift flagged (since 2026-12-20T10:00:00Z); accept it with `source accept I-2` or take the new text with `source refresh I-2`\n"
	if out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
	if got := e.stderr(); !strings.Contains(got, "I-3: check failed") || !strings.Contains(got, "tracker down") {
		t.Errorf("stderr = %q, want the failure of I-3", got)
	}

	fk.Set(sourceRef(14), receiveIssue(issuetracker.StateOpen))
	out, err = e.runWith(b, "source", "check", "--include-archived")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "I-4 owner/repo#15: no drift\n") || !strings.Contains(out, "I-2 owner/repo#13: drift still flagged since") {
		t.Fatalf("output = %q, want the archived I-4 and the still flagged I-2", out)
	}
}

func TestSourceCheckExitsZeroOnDrift(t *testing.T) {
	t.Parallel()
	e, b, fk := sourceEnv(t, 12)
	driftIssue(fk, 12)
	if _, err := e.runWith(b, "source", "check"); err != nil {
		t.Fatalf("check that found drift: %v, want exit 0", err)
	}
}

func TestSourceAccept(t *testing.T) {
	t.Parallel()
	e, b, fk := sourceEnv(t, 12)
	driftIssue(fk, 12)
	if _, err := e.runWith(b, "source", "check", "I-1"); err != nil {
		t.Fatal(err)
	}
	out, err := e.runWith(b, "source", "accept", "I-1")
	want := "I-1 owner/repo#12: accepted, the issue's current text is now the reviewed text; the brief is unchanged\n"
	if err != nil || out != want {
		t.Fatalf("accept: %q, %v; want %q", out, err, want)
	}
	out, err = e.runWith(b, "source", "check", "I-1")
	if err != nil || out != "I-1 owner/repo#12: no drift\n" {
		t.Fatalf("check after accept: %q, %v", out, err)
	}
	if show := e.mustRun("initiative", "show", "I-1", "--json"); !strings.Contains(show, "Make them.") || strings.Contains(show, "Changed.") {
		t.Errorf("initiative = %s, want the original brief", show)
	}
}

func TestSourceCheckJSON(t *testing.T) {
	t.Parallel()
	e, b, fk := sourceEnv(t, 12, 13)
	driftIssue(fk, 13)

	out, err := e.runWith(b, "source", "check", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var all []checkEntry
	if err := json.Unmarshal([]byte(out), &all); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if len(all) != 2 || all[0].State != service.DriftNone || all[1].State != service.DriftFlagged ||
		all[1].Initiative != "I-2" || all[1].Ref != "owner/repo#13" || !all[1].DriftFlaggedAt.Equal(sourceClock) {
		t.Fatalf("results = %+v", all)
	}

	out, err = e.runWith(b, "source", "check", "I-1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var one checkEntry
	if err := json.Unmarshal([]byte(out), &one); err != nil || one.Initiative != "I-1" || one.State != service.DriftNone {
		t.Fatalf("result = %+v, %v", one, err)
	}
}

func TestSourceCheckWithoutProviderNamesSetting(t *testing.T) {
	t.Parallel()
	e := newProjectEnv(t, "processor:\n  auto: false\n")
	e.mustRun("initiative", "create", "Plain")
	for _, args := range [][]string{{"source", "check", "I-1"}, {"source", "accept", "I-1"}} {
		_, err := e.run(args...)
		if err == nil || !strings.Contains(err.Error(), "issue_tracker.provider") {
			t.Errorf("%v: error = %v, want it to name issue_tracker.provider", args, err)
		}
	}
}

func TestSourceRefreshOutput(t *testing.T) {
	t.Parallel()
	e, b, fk := sourceEnv(t, 12)
	driftIssue(fk, 12)
	if _, err := e.runWith(b, "source", "check", "I-1"); err != nil {
		t.Fatal(err)
	}
	out, err := e.runWith(b, "source", "refresh", "I-1")
	want := "I-1 owner/repo#12: brief replaced with the issue's current text; the previous brief is kept as D-1\n"
	if err != nil || out != want {
		t.Fatalf("refresh: %q, %v; want %q", out, err, want)
	}
	show := e.mustRun("initiative", "show", "I-1", "--json")
	if !strings.Contains(show, "Changed.") || strings.Contains(show, `"drift":true`) {
		t.Errorf("initiative = %s, want the new brief and no drift", show)
	}
	out, err = e.runWith(b, "source", "check", "I-1")
	if err != nil || out != "I-1 owner/repo#12: no drift\n" {
		t.Fatalf("check after refresh: %q, %v", out, err)
	}
}

func TestSourceRefreshJSON(t *testing.T) {
	t.Parallel()
	e, b, fk := sourceEnv(t, 12)
	driftIssue(fk, 12)
	out, err := e.runWith(b, "source", "refresh", "I-1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		service.SourceView
		PreviousBrief string `json:"previous_brief"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if got.PreviousBrief != "D-1" || got.Namespace != "owner" || got.Number != 12 || got.Drift || !got.CheckedAt.Equal(sourceClock) {
		t.Errorf("result = %+v", got)
	}
}

func TestInitiativeShowPrintsSourceAndDrift(t *testing.T) {
	t.Parallel()
	e, b, fk := sourceEnv(t, 12)
	e.mustRun("initiative", "create", "Plain")

	show := func(id string) string {
		t.Helper()
		out, err := e.runWith(b, "initiative", "show", id)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	source := "source: owner/repo#12 https://github.com/owner/repo/issues/12 (checked 2026-12-20T10:00:00Z)\n"
	if _, err := e.runWith(b, "source", "check", "I-1"); err != nil {
		t.Fatal(err)
	}
	out := show("I-1")
	if !strings.Contains(out, source) || strings.Contains(out, "drift:") {
		t.Errorf("unflagged show = %q", out)
	}
	driftIssue(fk, 12)
	if _, err := e.runWith(b, "source", "check", "I-1"); err != nil {
		t.Fatal(err)
	}
	drift := "drift: flagged since 2026-12-20T10:00:00Z; run `ralph source accept I-1` or `ralph source refresh I-1`\n"
	if out := show("I-1"); !strings.Contains(out, source+drift) {
		t.Errorf("flagged show = %q, want %q", out, source+drift)
	}
	if out := show("I-2"); strings.Contains(out, "source:") || strings.Contains(out, "drift:") {
		t.Errorf("show without source = %q", out)
	}
}
