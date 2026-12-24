package cli

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
)

// outage is a server that goes away at the first request match accepts and
// stays away. With applied, that request is served and only its answer lost.
type outage struct {
	match   func(*http.Request) bool
	applied bool
	down    atomic.Bool
}

func (o *outage) takes(w http.ResponseWriter, r *http.Request, serve http.Handler) bool {
	if !o.down.Load() {
		if o.match == nil || !o.match(r) {
			return false
		}
		o.down.Store(true)
		if o.applied {
			serve.ServeHTTP(httptest.NewRecorder(), r)
		}
	}
	w.WriteHeader(http.StatusServiceUnavailable)
	return true
}

func write(method, suffix string) func(*http.Request) bool {
	return func(r *http.Request) bool { return r.Method == method && strings.HasSuffix(r.URL.Path, suffix) }
}

var (
	commitWrite = write(http.MethodPut, "/tasks/T-1/commit")
	headWrite   = write(http.MethodPut, "/work/milestones/M-1/head")
	statusWrite = write(http.MethodPost, "/tasks/T-1/status")
)

const unreportedPath = names.ProjectDir + "/" + names.UnreportedFile

// lose runs M-1 against a server that goes away as o says, with session as
// T-1's, and brings the server back.
func (c *loopClone) lose(o *outage, session func(taskID string) (harness.Result, error)) error {
	c.t.Helper()
	c.outage.Store(o)
	defer c.outage.Store(nil)
	c.fake.behave = func(_ context.Context, taskID string) (harness.Result, error) { return session(taskID) }
	_, err := c.command("loop", "--milestone", "M-1")
	c.fake.behave = func(_ context.Context, taskID string) (harness.Result, error) { return c.finish(taskID) }
	if !errors.Is(err, remote.ErrUnreachable) || errors.Is(err, errs.ErrNeedsHuman) || errors.Is(err, errs.ErrInterrupted) {
		c.t.Fatalf("error = %v, want a plain unreachable server\n%s", err, c.errOut)
	}
	wantOutput(c.t, err.Error(), "will be reported on the next run: ralph loop --milestone M-1", names.UnreportedFile)
	info, serr := os.Stat(filepath.Join(c.dir, unreportedPath))
	if serr != nil {
		c.t.Fatalf("no entry: %v", serr)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		c.t.Errorf("mode = %o", got)
	}
	return err
}

// loseAfterSession finishes T-1 as finish says and takes the server away before
// the loop reads the task again.
func (c *loopClone) loseAfterSession(finish func(taskID string) (harness.Result, error)) {
	c.t.Helper()
	o := &outage{}
	_ = c.lose(o, func(taskID string) (harness.Result, error) {
		res, err := finish(taskID)
		o.down.Store(true)
		return res, err
	})
}

// unfinished writes T-1's file and leaves its status alone.
func (c *loopClone) unfinished(taskID string) (harness.Result, error) {
	c.write(taskID+".txt", taskID+"\n")
	return harness.Result{Completed: true, Subtype: "success"}, nil
}

func (c *loopClone) task(id int64) service.TaskView {
	c.t.Helper()
	task, err := c.client().GetTask(c.t.Context(), id)
	if err != nil {
		c.t.Fatal(err)
	}
	return task
}

func (c *loopClone) wantNoEntry() {
	c.t.Helper()
	if _, err := os.Stat(filepath.Join(c.dir, unreportedPath)); !errors.Is(err, fs.ErrNotExist) {
		c.t.Errorf("the entry is left: %v", err)
	}
}

// wantReported requires T-1 recorded once, with no failure, and both tasks'
// commits pushed with the head recorded.
func (c *loopClone) wantReported() {
	c.t.Helper()
	branch := c.record().Branch
	task := c.task(1)
	if task.Status != "DONE" || task.FailureCount != 0 || task.Commit != c.tip(branch+"~1") {
		c.t.Errorf("T-1 = %s, %d failures, commit %q", task.Status, task.FailureCount, task.Commit)
	}
	if got := c.tip(branch + "~2"); got != c.tip("main") {
		c.t.Errorf("the branch has more than the two tasks' commits")
	}
	if got := c.record().HeadCommit; got != c.tip(branch) {
		c.t.Errorf("head = %s, want %s", got, c.tip(branch))
	}
	if got := c.onRemote(branch); got != c.tip(branch) {
		c.t.Errorf("remote has %q", got)
	}
	wantOutput(c.t, gitIn(c.t, c.dir, "log", "-1", "--format=%B", branch+"~1"), "T-1")
	c.wantNoEntry()
}

func TestConnectedLoopReportsOnTheNextRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		match   func(*http.Request) bool
		applied bool
	}{
		{"commit", commitWrite, false},
		{"commit with the answer lost", commitWrite, true},
		{"head", headWrite, false},
		{"head with the answer lost", headWrite, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newLoopClone(t, 2)

			_ = c.lose(&outage{match: tc.match, applied: tc.applied}, c.finish)

			entry := c.read(unreportedPath)
			committed := c.tip(c.record().Branch)
			wantOutput(t, entry, `"milestone": "M-1"`, `"task": "T-1"`, `"commit": "`+committed+`"`, `"head": "`+committed+`"`, "record_head")

			c.ok("loop", "--milestone", "M-1")
			wantOutput(t, c.errOut, "reported the kept result of T-1")
			c.wantReported()

			// The same entry again finds everything recorded.
			c.write(unreportedPath, entry)
			head := c.record().HeadCommit
			c.ok("loop", "--milestone", "M-1")
			c.wantReported()
			if got := c.record().HeadCommit; got != head {
				t.Errorf("head moved back to %s", got)
			}
		})
	}
}

func TestConnectedLoopReportsTheLastTask(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	_ = c.lose(&outage{match: commitWrite}, c.finish)
	wantOutput(t, c.ok("loop", "--milestone", "M-1", "--dry-run")+c.errOut, "the run would first report the results in ")

	// Still away at the replay: the entry stays.
	entry := c.read(unreportedPath)
	c.outage.Store(&outage{match: commitWrite})
	_, err := c.command("loop", "--milestone", "M-1")
	c.outage.Store(nil)
	if !errors.Is(err, remote.ErrUnreachable) || c.read(unreportedPath) != entry {
		t.Fatalf("error = %v", err)
	}
	wantOutput(t, err.Error(), "will be reported on the next run")

	c.ok("loop", "--milestone", "M-1")

	branch := c.record().Branch
	if task := c.task(1); task.Commit != c.tip(branch) || c.record().HeadCommit != c.tip(branch) {
		t.Errorf("commit %q, head %q", task.Commit, c.record().HeadCommit)
	}
	c.wantNoEntry()
	if n := c.fake.calls.Load(); n != 1 {
		t.Errorf("%d sessions ran", n)
	}
}

func TestConnectedLoopReportsBeforeFindingNothingToLoop(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.ok("milestone", "create", "I-1", "Empty")
	_ = c.lose(&outage{match: commitWrite}, c.finish)

	_, err := c.command("loop", "--milestone", "M-2")

	if !errors.Is(err, loop.ErrNothingToLoop) {
		t.Fatalf("error = %v\n%s", err, c.errOut)
	}
	if task := c.task(1); task.Commit != c.tip(c.record().Branch) {
		t.Errorf("commit %q", task.Commit)
	}
	c.wantNoEntry()
}

func TestConnectedLoopKeepsNothingToCommitAfterAFailedCommit(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	hooks := c.t.TempDir()
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, c.dir, "config", "core.hooksPath", hooks)

	_, err := c.command("loop", "--milestone", "M-1")

	if err == nil || !strings.Contains(err.Error(), "committing T-1") {
		t.Fatalf("error = %v", err)
	}
	c.wantNoEntry()
}

// Another milestone's run reports, and pushes, what an earlier one left.
func TestConnectedLoopReportsForAnotherMilestone(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.ok("milestone", "create", "I-1", "More")
	c.ok("task", "create", "M-2", "Another", "--description", "Make it.")
	c.ok("task", "update", "T-2", "--criteria", "It exists.")
	c.ok("task", "status", "T-2", "TODO")
	_ = c.lose(&outage{match: commitWrite}, c.finish)
	first := c.record().Branch

	c.ok("loop", "--milestone", "M-2")

	if task := c.task(1); task.Commit != c.tip(first) || c.onRemote(first) != c.tip(first) || c.record().HeadCommit != c.tip(first) {
		t.Errorf("T-1 commit %q, remote %q, head %q; want %s", task.Commit, c.onRemote(first), c.record().HeadCommit, c.tip(first))
	}
	c.wantNoEntry()
}

func TestConnectedLoopCommitsAnUnreadTaskOnTheNextRun(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 2)
	c.loseAfterSession(c.finish)
	branch := gitIn(t, c.dir, "rev-parse", "--abbrev-ref", "HEAD")
	if !strings.HasPrefix(branch, "ralph/") || c.tip("HEAD") != c.tip("main") {
		t.Fatalf("on %s at %s, want the uncommitted changes on the milestone branch", branch, c.tip("HEAD"))
	}
	wantOutput(t, c.read(unreportedPath), "read_status")

	c.ok("loop", "--milestone", "M-1")

	c.wantReported()
}

// A run that stopped between committing and noting it left only the parent and tree.
func TestConnectedLoopFindsTheCommitAlreadyMade(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 2)
	c.loseAfterSession(c.finish)
	gitIn(t, c.dir, "add", "T-1.txt")
	gitIn(t, c.dir, "commit", "-q", "-m", "T-1")

	c.ok("loop", "--milestone", "M-1")

	c.wantReported()
}

func TestConnectedLoopResumesAnUnreadUnfinishedTask(t *testing.T) {
	t.Parallel()
	for name, lose := range map[string]func(*loopClone){
		"status unread": func(c *loopClone) { c.loseAfterSession(c.unfinished) },
		"status unsent": func(c *loopClone) {
			// Armed by the session, as the loop's first status write precedes it.
			o := &outage{}
			_ = c.lose(o, func(taskID string) (harness.Result, error) {
				o.match = statusWrite
				return c.unfinished(taskID)
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newLoopClone(t, 2)
			lose(c)
			if task := c.task(1); task.Status != "IN_PROGRESS" || task.FailureCount != 0 {
				t.Fatalf("T-1 = %s with %d failures", task.Status, task.FailureCount)
			}

			c.ok("loop", "--milestone", "M-1")

			c.wantReported()
		})
	}
}

func TestConnectedLoopKeepsTheHeadOfAnUnfinishedTask(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	_ = c.lose(&outage{match: headWrite}, func(taskID string) (harness.Result, error) {
		c.commitFile("by-agent.txt")
		c.ok("task", "status", taskID, "BLOCKED", "--reason", "later")
		return harness.Result{Completed: true, Subtype: "success"}, nil
	})
	want := c.tip(c.record().Branch)

	_, err := c.command("loop", "--milestone", "M-1")

	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("error = %v", err)
	}
	if got := c.record().HeadCommit; got != want {
		t.Errorf("head = %s, want %s", got, want)
	}
	c.wantNoEntry()
}

func (c *loopClone) commitFile(name string) {
	c.t.Helper()
	c.write(name, name+"\n")
	gitIn(c.t, c.dir, "add", "--", name)
	gitIn(c.t, c.dir, "commit", "-q", "-m", name)
}

// otherMilestone plans M-2, whose run replays what M-1's left.
func (c *loopClone) otherMilestone() {
	c.t.Helper()
	c.ok("milestone", "create", "I-1", "Other")
	c.ok("task", "create", "M-2", "Another", "--description", "Make it.")
	c.ok("task", "update", "T-2", "--criteria", "It exists.")
	c.ok("task", "status", "T-2", "TODO")
}

// stopsForAPerson requires a run to stop, naming the file and at, and to keep
// the entry.
func (c *loopClone) stopsForAPerson(milestone, at string, parts ...string) {
	c.t.Helper()
	calls := c.fake.calls.Load()
	_, err := c.command("loop", "--milestone", milestone)
	if !errors.Is(err, errs.ErrNeedsHuman) {
		c.t.Fatalf("error = %v, want one needing a person\n%s", err, c.errOut)
	}
	wantOutput(c.t, err.Error(), append([]string{filepath.Join(names.ProjectDir, names.UnreportedFile), at}, parts...)...)
	wantOutput(c.t, c.read(unreportedPath), `"task": "T-1"`)
	if got := c.fake.calls.Load(); got != calls {
		c.t.Errorf("%d sessions ran", got-calls)
	}
}

func TestConnectedLoopStopsOnAContradictedResult(t *testing.T) {
	t.Parallel()
	unsent := func(c *loopClone) string {
		_ = c.lose(&outage{match: commitWrite}, c.finish)
		return "commit " + c.tip(c.record().Branch)[:7]
	}
	unread := func(c *loopClone) string {
		c.loseAfterSession(c.finish)
		return "uncommitted changes on " + c.tip("main")[:7]
	}
	for _, tc := range []struct {
		name string
		lose func(*loopClone) string
		then func(*loopClone)
		want string
	}{
		{"reopened", unsent, func(c *loopClone) {
			if _, err := c.client().ReopenTask(c.t.Context(), 1, "lost"); err != nil {
				c.t.Fatal(err)
			}
		}, "T-1 is TODO, not DONE"},
		{"another commit", unsent, func(c *loopClone) {
			if err := c.client().RecordTaskCommit(c.t.Context(), 1, c.tip("main")); err != nil {
				c.t.Fatal(err)
			}
		}, "another commit"},
		{"another head", unsent, func(c *loopClone) {
			gitIn(c.t, c.dir, "switch", "-q", "-c", "other", "main")
			c.commitFile("elsewhere.txt")
			if err := c.client().RecordMilestoneHead(c.t.Context(), 1, c.tip("HEAD")); err != nil {
				c.t.Fatal(err)
			}
		}, "another head"},
		{"rewritten branch", unsent, func(c *loopClone) {
			gitIn(c.t, c.dir, "branch", "-f", c.record().Branch, "main")
		}, "no longer on branch"},
		{"claimed", unsent, func(c *loopClone) {
			c.ok("loop", "release", "M-1", "--yes")
			c.claim(1, otherHolder)
			c.otherMilestone()
		}, "is claimed by "},
		{"milestone deleted", unsent, func(c *loopClone) {
			c.ok("loop", "release", "M-1", "--yes")
			c.otherMilestone()
			c.ok("milestone", "delete", "M-1", "--yes", "--force")
		}, "M-1 no longer exists"},
		{"changes gone", unread, func(c *loopClone) {
			if err := os.Remove(filepath.Join(c.dir, "T-1.txt")); err != nil {
				c.t.Fatal(err)
			}
		}, "not as the task left them"},
		{"changes added to", unread, func(c *loopClone) { c.write("mine.txt", "mine\n") }, "not as the task left them"},
		{"another branch", unread, func(c *loopClone) {
			gitIn(c.t, c.dir, "stash", "push", "-q", "-u", "--", "T-1.txt")
			gitIn(c.t, c.dir, "switch", "-q", "main")
		}, "is not checked out"},
		{"reconnected", unsent, func(c *loopClone) {
			c.write(unreportedPath, strings.Replace(c.read(unreportedPath), `"project": "alpha"`, `"project": "beta"`, 1))
		}, "no longer connected to"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newLoopClone(t, 1)
			at := tc.lose(c)
			tc.then(c)
			milestone := "M-1"
			if tc.name == "milestone deleted" || tc.name == "claimed" {
				milestone = "M-2"
			}
			c.stopsForAPerson(milestone, at, tc.want)
		})
	}
}

func TestConnectedLoopStopsOnACancelledUnreadTask(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	c.loseAfterSession(c.unfinished)
	c.ok("task", "status", "T-1", "TODO")
	c.ok("task", "status", "T-1", "CANCELLED")
	c.otherMilestone()

	c.stopsForAPerson("M-2", "uncommitted changes on ", "T-1 is CANCELLED")
}

func TestConnectedLoopStopsOnACorruptFile(t *testing.T) {
	t.Parallel()
	c := newLoopClone(t, 1)
	for i, content := range []string{
		"", "{", "{}", `{"entries": []}`, `{"entries": [{}]}`, `{"entries": [], "more": 1}`,
		`{"entries": [{"milestone": "M-1", "task": "T-1", "branch": "b", "remaining": ["record_head"]}]}`,
		`{"entries": [{"milestone": "M-1", "task": "T-1", "branch": "b", "head": "--all", "remaining": ["record_head"]}]}`,
	} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			c.t = t
			c.write(unreportedPath, content)
			_, err := c.command("loop", "--milestone", "M-1")
			if !errors.Is(err, errs.ErrNeedsHuman) {
				t.Fatalf("error = %v, want one needing a person", err)
			}
			wantOutput(t, err.Error(), unreportedPath, "is corrupt")
			if c.read(unreportedPath) != content || c.fake.calls.Load() != 0 {
				t.Error("the file changed or a session ran")
			}
			wantOutput(t, c.ok("loop", "--milestone", "M-1", "--dry-run")+c.errOut, "would refuse: ", "is corrupt")
		})
	}
}
