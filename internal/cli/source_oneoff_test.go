package cli

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
	"github.com/bengearig/ralph/internal/service"
)

var hiddenID = regexp.MustCompile(`\b[IM]-\d+\b`)

// linkOneOff gives the one-off task a source record on its hidden
// initiative, written straight through the store.
func linkOneOff(t *testing.T, e *planEnv, taskID string, number int) {
	t.Helper()
	ctx := context.Background()
	a, err := openApp(ctx, e.rt, globalFlags(t, e.rt))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	tid, err := domain.ParseID(domain.KindTask, taskID)
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.local.st.GetTask(ctx, tid)
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.local.st.GetMilestone(ctx, task.MilestoneID)
	if err != nil {
		t.Fatal(err)
	}
	issue := receiveIssue(issuetracker.StateOpen)
	ref := sourceRef(number)
	src := domain.InitiativeSource{
		InitiativeID: m.InitiativeID,
		Provider:     ref.Provider, Namespace: ref.Namespace, Repository: ref.Repository, IssueNumber: ref.Number,
		URL:          issue.URL,
		SnapshotHash: issuetracker.Hash(issuetracker.Text(issue)),
		Revision:     issue.Revision,
		CheckedAt:    sourceClock,
	}
	if err := a.local.st.CreateInitiativeSource(ctx, &src); err != nil {
		t.Fatal(err)
	}
}

func oneOffSourceEnv(t *testing.T) (*planEnv, *builder, *fake.Tracker) {
	t.Helper()
	e, b, fk := receiveEnv(t, issuetracker.StateOpen)
	b.clock = func() time.Time { return sourceClock }
	e.mustRun("task", "quick", "Fix it")
	linkOneOff(t, e, "T-1", 12)
	return e, b, fk
}

func noHiddenIDs(t *testing.T, what, out string) {
	t.Helper()
	if m := hiddenID.FindString(out); m != "" {
		t.Errorf("%s names %s: %q", what, m, out)
	}
}

func TestSourceCheckOneOff(t *testing.T) {
	t.Parallel()
	e, b, fk := oneOffSourceEnv(t)

	check := func(name, want string) {
		t.Helper()
		out, err := e.runWith(b, "source", "check", "T-1")
		if err != nil || out != want {
			t.Fatalf("%s: %q, %v; want %q", name, out, err, want)
		}
		noHiddenIDs(t, name, out)
	}
	check("no drift", "T-1 owner/repo#12: no drift\n")
	driftIssue(fk, 12)
	check("flagged", "T-1 owner/repo#12: drift flagged (since 2026-12-20T10:00:00Z); accept it with `source accept T-1` or take the new text with `source refresh T-1`\n")
	check("still flagged", "T-1 owner/repo#12: drift still flagged since 2026-12-20T10:00:00Z\n")
	fk.Set(sourceRef(12), receiveIssue(issuetracker.StateOpen))
	check("cleared", "T-1 owner/repo#12: drift cleared, the issue matches again\n")

	driftIssue(fk, 12)
	out, err := e.runWith(b, "source", "check", "T-1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got service.CheckResult
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Initiative != "T-1" || got.State != service.DriftFlagged {
		t.Errorf("json = %s, want T-1 flagged", out)
	}
	noHiddenIDs(t, "json", out)
}

func TestSourceAcceptOneOff(t *testing.T) {
	t.Parallel()
	e, b, fk := oneOffSourceEnv(t)
	driftIssue(fk, 12)
	if _, err := e.runWith(b, "source", "check", "T-1"); err != nil {
		t.Fatal(err)
	}
	out, err := e.runWith(b, "source", "accept", "T-1")
	want := "T-1 owner/repo#12: accepted, the issue's current text is now the reviewed text; the brief is unchanged\n"
	if err != nil || out != want {
		t.Fatalf("accept: %q, %v; want %q", out, err, want)
	}
	out, err = e.runWith(b, "source", "check", "T-1")
	if err != nil || out != "T-1 owner/repo#12: no drift\n" {
		t.Fatalf("check after accept: %q, %v", out, err)
	}
	out, err = e.runWith(b, "source", "accept", "T-1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got["initiative"] != "T-1" {
		t.Errorf("json = %s, want initiative T-1", out)
	}
	noHiddenIDs(t, "accept json", out)
}

func TestSourceCheckAllIncludesOneOffs(t *testing.T) {
	t.Parallel()
	e, b, fk := sourceEnv(t, 12, 13)
	e.mustRun("task", "quick", "Fix it")
	e.mustRun("task", "quick", "Fix more")
	linkOneOff(t, e, "T-1", 12)
	linkOneOff(t, e, "T-2", 14)
	fk.Set(sourceRef(14), receiveIssue(issuetracker.StateOpen))
	fk.SetReadError(sourceRef(13), errors.New("tracker down"))

	out, err := e.runWith(b, "source", "check")
	if code := exitCode(t, err); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	want := "I-1 owner/repo#12: no drift\n" +
		"T-1 owner/repo#12: no drift\n" +
		"T-2 owner/repo#14: no drift\n"
	if out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
	if got := e.stderr(); !strings.Contains(got, "I-2: check failed") {
		t.Errorf("stderr = %q, want the failure of I-2", got)
	}

	fk.SetReadError(sourceRef(14), errors.New("tracker down"))
	fk.SetReadError(sourceRef(13), nil)
	out, err = e.runWith(b, "source", "check")
	if code := exitCode(t, err); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(out, "I-2 owner/repo#13") || !strings.Contains(out, "T-1 owner/repo#12") {
		t.Errorf("a failing one-off stopped the others: %q", out)
	}
	if got := e.stderr(); !strings.Contains(got, "T-2: check failed") {
		t.Errorf("stderr = %q, want the failure of T-2", got)
	}
	noHiddenIDs(t, "stderr", e.stderr())
}

func TestSourceCheckHiddenInitiativeIDIsNotFound(t *testing.T) {
	t.Parallel()
	e, b, _ := oneOffSourceEnv(t)
	for _, cmd := range []string{"check", "accept"} {
		if _, err := e.runWith(b, "source", cmd, "I-1"); err == nil || !strings.Contains(err.Error(), "not found") {
			t.Errorf("source %s I-1 = %v, want not found", cmd, err)
		}
	}
}

func TestSourceOneOffOfRealMilestoneRefused(t *testing.T) {
	t.Parallel()
	e, b, _ := sourceEnv(t, 12)
	e.mustRun("milestone", "create", "I-1", "Part")
	e.mustRun("task", "create", "M-1", "Real")
	for _, cmd := range []string{"check", "accept"} {
		_, err := e.runWith(b, "source", cmd, "T-1")
		if err == nil || !strings.Contains(err.Error(), "T-1 is not a one-off task; use its initiative I-1") {
			t.Errorf("source %s T-1 = %v, want the refusal naming I-1", cmd, err)
		}
	}
}

func TestTaskShowPrintsSourceOfOneOff(t *testing.T) {
	t.Parallel()
	e, b, fk := oneOffSourceEnv(t)
	e.mustRun("task", "quick", "Plain")

	out, err := e.runWith(b, "task", "show", "T-1")
	if err != nil {
		t.Fatal(err)
	}
	source := "source: owner/repo#12 https://github.com/owner/repo/issues/12 (checked 2026-12-20T10:00:00Z)\n"
	if !strings.Contains(out, source) || strings.Contains(out, "drift:") {
		t.Errorf("unflagged show = %q", out)
	}
	driftIssue(fk, 12)
	if _, err := e.runWith(b, "source", "check", "T-1"); err != nil {
		t.Fatal(err)
	}
	out, err = e.runWith(b, "task", "show", "T-1")
	if err != nil {
		t.Fatal(err)
	}
	drift := "drift: flagged since 2026-12-20T10:00:00Z; run `ralph source accept T-1` or `ralph source refresh T-1`\n"
	if !strings.Contains(out, source) || !strings.Contains(out, drift) {
		t.Errorf("flagged show = %q", out)
	}
	noHiddenIDs(t, "task show", out)
	out, err = e.runWith(b, "task", "show", "T-1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"source"`) {
		t.Errorf("json = %s, want a source", out)
	}
	noHiddenIDs(t, "task show json", out)

	out, err = e.runWith(b, "task", "show", "T-2")
	if err != nil || strings.Contains(out, "source:") {
		t.Errorf("plain one-off show = %q, %v", out, err)
	}
}
