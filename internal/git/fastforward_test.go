package git

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// behindBranch creates branch at main's tip, then advances main and leaves it
// checked out.
func behindBranch(t *testing.T) (r Repo, tip string) {
	t.Helper()
	r = newRepo(t)
	mustRun(t, r, "branch", "topic")
	commitFile(t, r, "ahead.txt", "a\n", "ahead")
	return r, mustRun(t, r, "rev-parse", "main")
}

func TestFastForwardFromLocalRef(t *testing.T) {
	t.Parallel()
	for _, checkedOut := range []bool{false, true} {
		r, tip := behindBranch(t)
		if checkedOut {
			mustRun(t, r, "switch", "--quiet", "topic")
		}
		before := mustRun(t, r, "rev-parse", "topic")
		if err := r.CheckFastForwardFrom(context.Background(), "topic", "refs/heads/main"); err != nil {
			t.Fatalf("checkedOut=%t: check: %v", checkedOut, err)
		}
		if got := mustRun(t, r, "rev-parse", "topic"); got != before {
			t.Errorf("checkedOut=%t: check moved topic", checkedOut)
		}
		if err := r.FastForwardFrom(context.Background(), "topic", "refs/heads/main"); err != nil {
			t.Fatalf("checkedOut=%t: %v", checkedOut, err)
		}
		if got := mustRun(t, r, "rev-parse", "topic"); got != tip {
			t.Errorf("checkedOut=%t: topic = %s, want %s", checkedOut, got, tip)
		}
		if got := mustRun(t, r, "status", "--porcelain"); got != "" {
			t.Errorf("checkedOut=%t: status = %q", checkedOut, got)
		}
	}
}

func TestFastForwardFromRefusals(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, r Repo)
		want    string
	}{
		"dirty": {func(t *testing.T, r Repo) {
			mustRun(t, r, "switch", "--quiet", "topic")
			write(t, r.Dir, "wip.txt", "wip\n")
		}, "wip.txt"},
		"another work tree": {func(t *testing.T, r Repo) {
			mustRun(t, r, "worktree", "add", "--quiet", filepath.Join(t.TempDir(), "wt"), "topic")
		}, "checked out in another work tree"},
		"diverged": {func(t *testing.T, r Repo) {
			mustRun(t, r, "switch", "--quiet", "topic")
			commitFile(t, r, "own.txt", "o\n", "own")
		}, "diverged"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, _ := behindBranch(t)
			tc.prepare(t, r)
			before := mustRun(t, r, "rev-parse", "topic")
			for what, f := range map[string]func(context.Context, string, string) error{
				"check": r.CheckFastForwardFrom, "move": r.FastForwardFrom,
			} {
				err := f(context.Background(), "topic", "refs/heads/main")
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("%s: err = %v, want %q", what, err, tc.want)
				}
			}
			if got := mustRun(t, r, "rev-parse", "topic"); got != before {
				t.Errorf("topic moved to %s", got)
			}
		})
	}
}

func TestFastForwardFromNothingToBring(t *testing.T) {
	t.Parallel()
	r, tip := behindBranch(t)
	if err := r.FastForwardFrom(context.Background(), "main", "refs/heads/topic"); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, r, "rev-parse", "main"); got != tip {
		t.Errorf("main = %s, want %s", got, tip)
	}
}
