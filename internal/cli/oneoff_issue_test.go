package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
	"github.com/bengearig/ralph/internal/issuetracker/fake"
)

const writeBackConfig = "embeddings:\n  provider: none\nprocessor:\n  auto: false\nissue_tracker:\n  provider: github\n"

// writeProjectConfig replaces the project's configuration file.
func writeProjectConfig(t *testing.T, e *planEnv, yaml string) {
	t.Helper()
	path := config.ProjectPath(e.rt.WorkDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
}

// issueLoopEnv is a loop environment whose issue tracker is a fake holding
// issue 12.
func issueLoopEnv(t *testing.T, yaml string) (*loopEnv, *builder, *fake.Tracker) {
	t.Helper()
	e := newLoopEnv(t, 0)
	writeProjectConfig(t, e.planEnv, yaml)
	fk := fake.New()
	fk.Set(receiveRef, receiveIssue(issuetracker.StateOpen))
	b := newBuilder(e.rt)
	b.tracker = fk
	b.writeBackTracker = func() (issuetracker.Tracker, error) { return fk, nil }
	return e, b, fk
}

func (e *loopEnv) runOK(b *builder, args ...string) string {
	e.t.Helper()
	out, err := e.runWith(b, args...)
	if err != nil {
		e.t.Fatalf("%v: %v\n%s", args, err, e.errOut)
	}
	e.noHiddenIDs("output of "+strings.Join(args, " "), out)
	e.noHiddenIDs("error stream of "+strings.Join(args, " "), e.errOut.String())
	return out
}

// startIssueOneOff creates a one-off from issue 12 and makes it ready to loop.
func (e *loopEnv) startIssueOneOff(b *builder) string {
	e.t.Helper()
	e.runOK(b, "receive", "--issue", "owner/repo#12", "--task", "--no-session")
	e.runOK(b, "task", "update", "T-1", "--criteria", "Widgets exist.")
	e.runOK(b, "task", "status", "T-1", "TODO")
	e.fake.task = "T-1"
	return "T-1"
}

// mergeBranchOnRemote merges the branch into main on the bare remote.
func (e *loopEnv) mergeBranchOnRemote(branch string) {
	e.t.Helper()
	e.git("push", "--quiet", "origin", branch)
	clone := filepath.Join(e.t.TempDir(), "clone")
	gitIn(e.t, e.t.TempDir(), "clone", "-q", "--branch", "main", e.remote, clone)
	gitIn(e.t, clone, "config", "user.name", "Other")
	gitIn(e.t, clone, "config", "user.email", "other@example.com")
	gitIn(e.t, clone, "merge", "--quiet", "--no-ff", "-m", "merge one-off", "origin/"+branch)
	gitIn(e.t, clone, "push", "--quiet", "origin", "main")
}

func TestOneOffIssueEndToEnd(t *testing.T) {
	t.Parallel()
	e, b, fk := issueLoopEnv(t, writeBackConfig)
	id := e.startIssueOneOff(b)

	out := e.runOK(b, "loop", "--task", id)
	mustContain(t, out, id+": completed after 1 iteration(s)")
	e.runOK(b, "process", "--once")
	if state := issueState(t, fk); state != issuetracker.StateOpen {
		t.Fatalf("state after the loop = %q, want open", state)
	}

	e.mergeBranchOnRemote("ralph/t-1-add-widgets")
	out = e.runOK(b, "sync")
	mustContain(t, out, "recorded merged: "+id)
	e.runOK(b, "process", "--once")

	if state := issueState(t, fk); state != issuetracker.StateClosed {
		t.Errorf("state = %q, want closed", state)
	}
	var marker string
	for _, c := range fk.Calls() {
		if c.Op == fake.OpUpsert {
			if marker != "" && c.Marker != marker {
				t.Fatalf("markers %q and %q, want one comment", marker, c.Marker)
			}
			marker = c.Marker
		}
	}
	body, ok := fk.Comment(receiveRef, marker)
	if !ok || !strings.Contains(body, "| T-1: Add widgets | MERGED |") {
		t.Fatalf("comment = %q, %t; want the one-off table with T-1 MERGED", body, ok)
	}
	for _, c := range fk.Calls() {
		if c.Op == fake.OpUpsert && (strings.Contains(c.Body, "I-") || strings.Contains(c.Body, "M-")) {
			t.Errorf("upserted comment names a hidden ID: %q", c.Body)
		}
	}
	closes := 0
	for _, c := range fk.Calls() {
		if c.Op == fake.OpClose {
			closes++
		}
	}
	if closes != 1 {
		t.Errorf("closes = %d, want 1", closes)
	}

	ctx := context.Background()
	a, err := openApp(ctx, e.rt, globalFlags(t, e.rt))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	es, err := a.local.st.ListEvents(ctx, a.local.project.Project.ID, event.Filter{})
	if err != nil || len(es) == 0 {
		t.Fatalf("events = %d, %v", len(es), err)
	}
	// The plan's own initiative and milestone are I-1 and M-1; the one-off's
	// hidden pair is the next of each.
	for _, ev := range es {
		for _, hidden := range []string{"I-2", "M-2"} {
			if strings.Contains(string(ev.Payload), hidden) {
				t.Errorf("payload of %s has %s: %s", ev.Type, hidden, ev.Payload)
			}
		}
	}
}

func issueState(t *testing.T, fk *fake.Tracker) string {
	t.Helper()
	issue, err := fk.Read(context.Background(), receiveRef)
	if err != nil {
		t.Fatal(err)
	}
	return issue.State
}

func TestSourceAfterConversion(t *testing.T) {
	t.Parallel()
	e, b, _ := oneOffSourceEnv(t)
	e.mustRun("task", "convert", "T-1")

	out, err := e.runWith(b, "source", "check", "I-1")
	if err != nil || out != "I-1 owner/repo#12: no drift\n" {
		t.Fatalf("source check I-1 = %q, %v", out, err)
	}
	for _, cmd := range []string{"check", "accept"} {
		_, err := e.runWith(b, "source", cmd, "T-1")
		if err == nil || !strings.Contains(err.Error(), "T-1 is not a one-off task; use its initiative I-1") {
			t.Errorf("source %s T-1 = %v, want the refusal naming I-1", cmd, err)
		}
	}
}

func TestNotifyOneOffWriteBackOff(t *testing.T) {
	t.Parallel()
	e, b, fk := issueLoopEnv(t, "embeddings:\n  provider: none\nprocessor:\n  auto: false\nissue_tracker:\n  provider: github\n  write_back: false\n")
	id := e.startIssueOneOff(b)

	e.runOK(b, "loop", "--task", id)
	e.runOK(b, "process", "--once")
	e.mergeBranchOnRemote("ralph/t-1-add-widgets")
	e.runOK(b, "sync")
	e.runOK(b, "process", "--once")

	for _, c := range fk.Calls() {
		if c.Op != fake.OpRead {
			t.Errorf("tracker call %+v, want only reads", c)
		}
	}
	if state := issueState(t, fk); state != issuetracker.StateOpen {
		t.Errorf("state = %q, want open", state)
	}
	if out := e.runOK(b, "source", "check", id); !strings.Contains(out, id+" owner/repo#12") {
		t.Errorf("source check = %q", out)
	}
}
