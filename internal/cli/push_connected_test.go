package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/loop"
)

const hookReason = "pushes are closed today"

// rejectPushes makes the bare remote refuse every push until the returned
// function is called.
func (c *loopClone) rejectPushes() func() {
	c.t.Helper()
	hook := filepath.Join(c.bare, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho '"+hookReason+"' >&2\nexit 1\n"), 0o755); err != nil {
		c.t.Fatal(err)
	}
	gitIn(c.t, c.bare, "config", "core.hooksPath", filepath.Join(c.bare, "hooks"))
	return func() {
		c.t.Helper()
		if err := os.Remove(hook); err != nil {
			c.t.Fatal(err)
		}
	}
}

// onRemote is the bare remote's tip of branch, or "".
func (c *loopClone) onRemote(branch string) string {
	c.t.Helper()
	return gitIn(c.t, c.bare, "for-each-ref", "--format=%(objectname)", "refs/heads/"+branch)
}

func TestConnectedLoopPushesAfterEachTask(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 2)
	c.fake.behave = func(_ context.Context, taskID string) (harness.Result, error) {
		if taskID == "T-2" {
			branch := c.record().Branch
			if got, want := c.onRemote(branch), c.tip(branch); got != want {
				t.Errorf("before T-2 the remote has %q, want %s", got, want)
			}
		} else if out := gitIn(t, c.bare, "for-each-ref", "refs/heads/ralph/"); out != "" {
			t.Errorf("a branch without commits was pushed: %s", out)
		}
		return c.finish(taskID)
	}

	c.ok("loop", "--milestone", "M-1")

	branch := c.record().Branch
	if got, want := c.onRemote(branch), c.tip(branch); got != want {
		t.Errorf("remote has %q, want %s", got, want)
	}
	if got := gitIn(t, c.dir, "rev-parse", "--abbrev-ref", branch+"@{upstream}"); got != "origin/"+branch {
		t.Errorf("upstream = %q", got)
	}
	wantOutput(t, c.errOut, "pushed "+branch+" to origin")
}

func TestConnectedLoopStopsOnARejectedPushAndPushesFirstNextRun(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 2)
	accept := c.rejectPushes()

	_, err := c.command("loop", "--milestone", "M-1")

	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("error = %v, want one needing a person", err)
	}
	branch := c.record().Branch
	wantOutput(t, err.Error(), "pushing "+branch+" to origin failed", hookReason, "pre-receive hook declined", "rerun: ralph loop --milestone M-1")
	wantOutput(t, c.errOut, "■ ")
	wantOutput(t, c.out, loop.StopNeedsHuman)
	head := c.tip(branch)
	gitIn(t, c.dir, "cat-file", "-e", branch+":T-1.txt")
	if got := c.record().HeadCommit; got != head {
		t.Errorf("recorded head %s, want %s", got, head)
	}
	task, err := c.client().GetTask(t.Context(), 1)
	if err != nil || task.Status != "DONE" || task.Commit != head {
		t.Errorf("T-1 = %s with commit %q, %v; want DONE with %s", task.Status, task.Commit, err, head)
	}
	if claims := c.claims(); len(claims) != 0 {
		t.Errorf("claims = %+v", claims)
	}

	if _, err := c.command("loop", "--milestone", "M-1"); !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("still rejected: %v", err)
	}
	if n := c.fake.calls.Load(); n != 1 {
		t.Fatalf("%d sessions ran, want only T-1's", n)
	}

	accept()
	c.fake.behave = func(_ context.Context, taskID string) (harness.Result, error) {
		if got := c.onRemote(branch); got != head {
			t.Errorf("before %s the remote has %q, want %s", taskID, got, head)
		}
		return c.finish(taskID)
	}
	c.ok("loop", "--milestone", "M-1")
	if got, want := c.onRemote(branch), c.tip(branch); got != want || want == head {
		t.Errorf("remote has %q, want %s beyond %s", got, want, head)
	}
}

func TestConnectedLoopRetriesThePushOfTheLastTask(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.ok("task", "quick", "Fix the hinge", "--description", "Fix it.", "--criteria", "Fixed.")
	accept := c.rejectPushes()

	for _, run := range []struct{ flag, id string }{{"--milestone", "M-1"}, {"--task", "T-2"}} {
		if _, err := c.command("loop", run.flag, run.id); !errors.Is(err, errs.ErrNeedsHuman) {
			t.Fatalf("%s: %v", run.id, err)
		} else {
			wantOutput(t, err.Error(), "rerun: ralph loop "+run.flag+" "+run.id)
		}
	}
	accept()
	for _, run := range []struct{ flag, id string }{{"--milestone", "M-1"}, {"--task", "T-2"}} {
		wantOutput(t, c.ok("loop", run.flag, run.id, "--dry-run")+c.errOut, "the run would push ")
		c.ok("loop", run.flag, run.id)
		wantOutput(t, c.errOut, "pushed ")
		if _, err := c.command("loop", run.flag, run.id); !errors.Is(err, loop.ErrNothingToLoop) {
			t.Errorf("%s once pushed: %v", run.id, err)
		}
	}
	for _, branch := range strings.Fields(gitIn(t, c.dir, "for-each-ref", "--format=%(refname:short)", "refs/heads/ralph/")) {
		if got, want := c.onRemote(branch), c.tip(branch); got != want {
			t.Errorf("remote has %q of %s, want %s", got, branch, want)
		}
	}
	if n := c.fake.calls.Load(); n != 2 {
		t.Errorf("%d sessions ran, want 2", n)
	}

	// A branch deleted on the remote once pushed is not brought back.
	branch := c.record().Branch
	gitIn(t, c.dir, "push", "-q", "origin", "--delete", branch)
	if _, err := c.command("loop", "--milestone", "M-1"); !errors.Is(err, loop.ErrNothingToLoop) {
		t.Errorf("after the delete: %v", err)
	}
}

func TestConnectedLoopDoesNotPushWhenTurnedOff(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 2)
	c.rt.Environ = append(c.rt.Environ, "RALPH_REMOTE__PUSH_AFTER_TASK=false")
	c.fake.behave = func(_ context.Context, taskID string) (harness.Result, error) {
		if taskID == "T-2" {
			c.ok("task", "status", taskID, "BLOCKED", "--reason", "later")
			return harness.Result{Completed: true, Subtype: "success"}, nil
		}
		return c.finish(taskID)
	}

	for range 2 {
		_, _ = c.command("loop", "--milestone", "M-1")
	}

	if n := c.fake.calls.Load(); n != 2 {
		t.Errorf("%d sessions ran", n)
	}
	if out := gitIn(t, c.bare, "for-each-ref", "refs/heads/ralph/"); out != "" {
		t.Errorf("pushed %q", out)
	}
}

func TestLocalModeLoopPushesNothing(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 2)
	if out, err := e.loop("--milestone", "M-1"); err != nil {
		t.Fatalf("loop: %v\n%s", err, out)
	}
	if out := gitIn(t, e.remote, "for-each-ref", "refs/heads/ralph/"); out != "" {
		t.Errorf("pushed %q", out)
	}
}
