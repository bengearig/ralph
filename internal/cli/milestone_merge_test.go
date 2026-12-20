package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
)

// mergeEnv has milestone M-1 DONE and drift-clean on its branch, ahead of
// main, with main checked out.
type mergeEnv struct {
	*loopEnv
	branch string
}

func newMergeEnv(t *testing.T) *mergeEnv {
	t.Helper()
	e := &mergeEnv{loopEnv: newLoopEnv(t, 1)}
	e.branch = e.plan("M-1").Branch
	if out, err := e.loop("--milestone", "M-1"); err != nil {
		t.Fatalf("loop: %v\n%s", err, out)
	}
	e.git("switch", "--quiet", "main")
	e.errOut.Reset()
	return e
}

func (e *mergeEnv) commit(file string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.rt.WorkDir, file), []byte(file+"\n"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	e.git("add", file)
	e.git("commit", "--quiet", "-m", "add "+file)
}

func TestMilestoneMerge(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	from := e.git("rev-parse", "main")
	to := e.git("rev-parse", e.branch)

	out, err := e.run("milestone", "merge", "M-1")
	if err != nil {
		t.Fatalf("merge: %v\n%s", err, e.errOut)
	}
	want := "merged M-1 into main: " + from[:12] + ".." + to[:12] + "\nbranch " + e.branch + " kept\nrecorded as merged\n"
	if out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	if got := e.git("branch", "--show-current"); got != "main" {
		t.Errorf("on %q, want main", got)
	}
	if got := e.git("rev-parse", "main"); got != to {
		t.Errorf("main = %s, want %s", got, to)
	}

	if out := e.mustRun("milestone", "merge", "M-1", "--delete-branch"); out != "M-1 is already merged into main\n" {
		t.Errorf("second run = %q", out)
	}
	if e.git("branch", "--list", e.branch) == "" {
		t.Error("an already merged milestone's branch should be kept")
	}
}

func TestMilestoneMergeDeleteBranch(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	out := e.mustRun("milestone", "merge", "M-1", "--delete-branch")
	if !strings.Contains(out, "\ndeleted branch "+e.branch+"\n") {
		t.Errorf("output = %q", out)
	}
	if e.git("branch", "--list", e.branch) != "" {
		t.Error("branch should be gone")
	}
}

func TestMilestoneMergeDryRun(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	from := e.git("rev-parse", "main")
	to := e.git("rev-parse", e.branch)
	state := func() string {
		return e.git("rev-parse", "main") + e.git("branch", "--show-current") + e.git("branch", "--list") + e.git("status", "--porcelain")
	}
	before := state()

	out := e.mustRun("milestone", "merge", "M-1", "--dry-run")
	mustContain(t, out, "would merge M-1 into main: "+from[:12]+".."+to[:12], "would keep branch "+e.branch, "dry run: nothing changed")
	out = e.mustRun("milestone", "merge", "M-1", "--dry-run", "--delete-branch")
	mustContain(t, out, "would delete branch "+e.branch)
	if after := state(); after != before {
		t.Errorf("dry run changed the repository:\n%s\nto\n%s", before, after)
	}
}

func TestMilestoneMergeRefusals(t *testing.T) {
	t.Parallel()
	needsHuman := func(t *testing.T, e *mergeEnv, contains ...string) {
		t.Helper()
		for _, args := range [][]string{{"milestone", "merge", "M-1"}, {"--json", "milestone", "merge", "M-1"}} {
			out, err := e.run(args...)
			if !errors.Is(err, errs.ErrNeedsHuman) {
				t.Fatalf("%v: err = %v, want ErrNeedsHuman", args, err)
			}
			for _, c := range contains {
				if !strings.Contains(err.Error(), c) {
					t.Errorf("err = %q, want it to contain %q", err, c)
				}
			}
			if out != "" {
				t.Errorf("a refusal printed %q", out)
			}
		}
	}

	t.Run("not done", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		e.addTask("M-1", "more")
		needsHuman(t, e, "not DONE")
	})
	t.Run("drift", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		e.git("switch", "--quiet", e.branch)
		e.commit("extra.txt")
		e.git("switch", "--quiet", "main")
		needsHuman(t, e, names.Binary+" milestone reconcile M-1")
	})
	t.Run("dirty tree", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		if err := os.WriteFile(filepath.Join(e.rt.WorkDir, "scratch.txt"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		needsHuman(t, e, "scratch.txt")
	})
	t.Run("not a fast-forward", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		e.commit("mainline.txt")
		needsHuman(t, e, "rebase")
	})
	t.Run("running loop", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		lock, err := looplock.Acquire(looplock.Path(e.rt.WorkDir), "milestone M-9")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lock.Release() })
		_, err = e.run("milestone", "merge", "M-1")
		if err == nil || errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "loop") {
			t.Errorf("err = %v, want a plain error naming the loop", err)
		}
	})
	t.Run("missing milestone", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		_, err := e.run("milestone", "merge", "M-9")
		if err == nil || errors.Is(err, errs.ErrNeedsHuman) {
			t.Errorf("err = %v, want a plain error", err)
		}
	})
}

func TestMilestoneMergeJSON(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	from := e.git("rev-parse", "main")
	to := e.git("rev-parse", e.branch)
	out, err := e.run("--json", "milestone", "merge", "M-1")
	if err != nil {
		t.Fatalf("merge: %v\n%s", err, e.errOut)
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatalf("stdout is not a single JSON object: %v\n%s", err, out)
	}
	for _, k := range []string{"merged", "already_merged", "branch_deleted", "from", "to", "warnings"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("JSON lacks %q: %s", k, out)
		}
	}
	if raw["merged"] != true || raw["from"] != from || raw["to"] != to {
		t.Errorf("JSON = %s", out)
	}
	if w, ok := raw["warnings"].([]any); !ok || len(w) != 0 {
		t.Errorf("warnings = %v, want an empty array", raw["warnings"])
	}
	if e.errOut.Len() != 0 {
		t.Errorf("stderr = %q", e.errOut)
	}
}

func TestMilestoneMergeHelp(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	out := strings.Join(strings.Fields(e.mustRun("milestone", "merge", "--help")), " ")
	mustContain(t, out, "--dry-run", "--delete-branch", "never creates a merge commit", "never pushes", "left checked out", names.Binary+" milestone reconcile")
}

func TestMilestoneMergePrintsRecorded(t *testing.T) {
	t.Parallel()
	t.Run("dry run", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		if out := e.mustRun("milestone", "merge", "M-1", "--dry-run"); strings.Contains(out, "recorded") {
			t.Errorf("output = %q", out)
		}
		var res map[string]any
		e.mustJSON(&res, "milestone", "merge", "M-1", "--dry-run")
		if res["merged_recorded"] != false {
			t.Errorf("merged_recorded = %v, want false", res["merged_recorded"])
		}
	})
	t.Run("merged", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		var res map[string]any
		e.mustJSON(&res, "milestone", "merge", "M-1")
		if res["merged_recorded"] != true {
			t.Errorf("merged_recorded = %v, want true", res["merged_recorded"])
		}
	})
	t.Run("already merged", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		e.git("merge", "--quiet", "--ff-only", e.branch)
		want := "M-1 is already merged into main\nrecorded as merged\n"
		if out := e.mustRun("milestone", "merge", "M-1"); out != want {
			t.Errorf("first = %q, want %q", out, want)
		}
		if out := e.mustRun("milestone", "merge", "M-1"); out != "M-1 is already merged into main\n" {
			t.Errorf("second = %q", out)
		}
	})
}
