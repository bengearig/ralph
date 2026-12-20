package pullrequest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/gittest"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/service"
)

const testBranch = "ralph/M-1-work"

type readinessEnv struct {
	dir      string
	repo     git.Repo
	lockPath string
	cfg      *config.Config
	m        service.MilestoneView
	tasks    []service.TaskView
}

func gitCmd(t testing.TB, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// readinessTree is main with one commit, on the milestone branch.
var readinessTree = gittest.NewTemplate(func(t testing.TB, dir string) {
	gitCmd(t, dir, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", "README.md")
	gitCmd(t, dir, "commit", "--quiet", "-m", "initial")
	gitCmd(t, dir, "switch", "--quiet", "-c", testBranch)
})

func newReadinessEnv(t *testing.T) *readinessEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := readinessTree.Restore(t)
	cfg := &config.Config{}
	cfg.Loop.CommitPerTask = true
	return &readinessEnv{
		dir:      dir,
		repo:     git.Repo{Dir: dir, Exclude: ".ralph"},
		lockPath: filepath.Join(t.TempDir(), "loop.lock"),
		cfg:      cfg,
		m:        service.MilestoneView{ID: "M-1", Status: "DONE"},
		tasks:    []service.TaskView{{ID: "T-1", Status: "DONE", Commit: strings.Repeat("a", 40)}},
	}
}

func (e *readinessEnv) checkBranch(t *testing.T, branch string) []string {
	t.Helper()
	rs, err := Readiness(context.Background(), e.repo, e.lockPath, e.cfg, e.m, e.tasks, branch)
	if err != nil {
		t.Fatal(err)
	}
	if rs == nil {
		t.Fatal("reasons is nil, want an empty slice")
	}
	return rs
}

func (e *readinessEnv) check(t *testing.T) []string {
	t.Helper()
	return e.checkBranch(t, testBranch)
}

func (e *readinessEnv) dirty(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(e.dir, n), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func (e *readinessEnv) acquire(t *testing.T) *looplock.Lock {
	t.Helper()
	lock, err := looplock.Acquire(e.lockPath, "milestone M-9")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	return lock
}

func wantReasons(t *testing.T, got []string, contains ...string) {
	t.Helper()
	if len(got) != len(contains) {
		t.Fatalf("reasons = %q, want %d", got, len(contains))
	}
	for i, c := range contains {
		if !strings.Contains(got[i], c) {
			t.Errorf("reason %d = %q, want it to contain %q", i, got[i], c)
		}
	}
}

func TestReadinessReady(t *testing.T) {
	t.Parallel()
	e := newReadinessEnv(t)
	wantReasons(t, e.check(t))
}

func TestReadinessLock(t *testing.T) {
	t.Parallel()
	t.Run("known holder", func(t *testing.T) {
		t.Parallel()
		e := newReadinessEnv(t)
		e.acquire(t)
		got := e.check(t)
		wantReasons(t, got, "loop")
		for _, w := range []string{fmt.Sprintf("pid %d", os.Getpid()), "M-9", "may not have landed"} {
			if !strings.Contains(got[0], w) {
				t.Errorf("reason %q lacks %q", got[0], w)
			}
		}
	})
	t.Run("unreadable holder", func(t *testing.T) {
		t.Parallel()
		e := newReadinessEnv(t)
		e.acquire(t)
		if err := os.WriteFile(e.lockPath, []byte("garbage"), 0o644); err != nil {
			t.Fatal(err)
		}
		got := e.check(t)
		wantReasons(t, got, "a loop is running")
		if strings.Contains(got[0], "pid") {
			t.Errorf("generic reason names a pid: %q", got[0])
		}
	})
	t.Run("released", func(t *testing.T) {
		t.Parallel()
		e := newReadinessEnv(t)
		if err := e.acquire(t).Release(); err != nil {
			t.Fatal(err)
		}
		wantReasons(t, e.check(t))
	})
}

func TestReadinessDirtyTree(t *testing.T) {
	t.Parallel()
	t.Run("on the branch", func(t *testing.T) {
		t.Parallel()
		e := newReadinessEnv(t)
		e.dirty(t, "a.txt", "b.txt")
		got := e.check(t)
		wantReasons(t, got, "branch "+testBranch+" has uncommitted changes (a.txt, b.txt)")
	})
	t.Run("long list is truncated", func(t *testing.T) {
		t.Parallel()
		e := newReadinessEnv(t)
		var names []string
		for i := 0; i < maxDirtyListed+3; i++ {
			names = append(names, fmt.Sprintf("f%02d.txt", i))
		}
		e.dirty(t, names...)
		got := e.check(t)
		wantReasons(t, got, "(f00.txt, f01.txt, f02.txt, f03.txt, f04.txt and 3 more)")
		if strings.Contains(got[0], "f05.txt") {
			t.Errorf("reason lists a path past the cap: %q", got[0])
		}
	})
	t.Run("another branch", func(t *testing.T) {
		t.Parallel()
		e := newReadinessEnv(t)
		gitCmd(t, e.dir, "switch", "--quiet", "main")
		e.dirty(t, "a.txt")
		wantReasons(t, e.check(t))
	})
	t.Run("empty branch", func(t *testing.T) {
		t.Parallel()
		e := newReadinessEnv(t)
		e.dirty(t, "a.txt")
		wantReasons(t, e.checkBranch(t, ""))
	})
}

func TestReadinessUncommittedTasks(t *testing.T) {
	t.Parallel()
	t.Run("one task", func(t *testing.T) {
		t.Parallel()
		e := newReadinessEnv(t)
		e.tasks[0].Commit = ""
		got := e.check(t)
		wantReasons(t, got, "a task is DONE with no recorded commit (T-1); this is a false positive if a task changed no files, and --force skips the check")
	})
	t.Run("several tasks", func(t *testing.T) {
		t.Parallel()
		e := newReadinessEnv(t)
		e.tasks = []service.TaskView{
			{ID: "T-1", Status: "DONE"},
			{ID: "T-2", Status: "DONE", Commit: "abc"},
			{ID: "T-3", Status: "DONE"},
			{ID: "T-4", Status: "CANCELLED"},
		}
		wantReasons(t, e.check(t), "tasks are DONE with no recorded commit (T-1, T-3);")
	})
	t.Run("commit_per_task off", func(t *testing.T) {
		t.Parallel()
		e := newReadinessEnv(t)
		e.tasks[0].Commit = ""
		e.cfg.Loop.CommitPerTask = false
		wantReasons(t, e.check(t))
	})
}

func TestReadinessMilestoneNotDone(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"IN_PROGRESS", "READY", "EMPTY"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			e := newReadinessEnv(t)
			e.m.Status = status
			wantReasons(t, e.check(t), fmt.Sprintf("M-1 is %s, not DONE", status))
		})
	}
}

func TestReadinessAllReasonsInOrder(t *testing.T) {
	t.Parallel()
	e := newReadinessEnv(t)
	e.acquire(t)
	e.dirty(t, "a.txt")
	e.tasks[0].Commit = ""
	e.m.Status = "IN_PROGRESS"
	wantReasons(t, e.check(t), "a loop", "uncommitted changes", "T-1", "M-1 is IN_PROGRESS")
}

func TestReadinessChangesNothing(t *testing.T) {
	t.Parallel()
	e := newReadinessEnv(t)
	e.dirty(t, "a.txt")
	lock := e.acquire(t)
	snapshot := func() string {
		return gitCmd(t, e.dir, "status", "--porcelain") + "|" + gitCmd(t, e.dir, "rev-parse", "HEAD", "--abbrev-ref", "HEAD")
	}
	before := snapshot()
	e.check(t)
	if after := snapshot(); after != before {
		t.Errorf("repository changed: %q -> %q", before, after)
	}
	if _, held, err := looplock.Probe(e.lockPath); err != nil || !held {
		t.Errorf("lock after check: held = %v, err = %v", held, err)
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	again, err := looplock.Acquire(e.lockPath, "milestone M-9")
	if err != nil {
		t.Fatalf("lock not acquirable after a check: %v", err)
	}
	_ = again.Release()
}
