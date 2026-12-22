package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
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
		lock, err := looplock.Acquire(config.LoopLockPath(e.rt.WorkDir, &config.Config{}), "milestone M-9")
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
	for _, k := range []string{"base_is_initiative_branch", "merged", "already_merged", "branch_deleted", "from", "to", "warnings"} {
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

func TestMilestoneMergeInitiativeBranch(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	const branch = "ralph/initiative/sso"
	from := e.git("rev-parse", "main")
	to := e.git("rev-parse", e.branch)
	e.git("branch", branch, "main")
	g := domain.InitiativeGit{Branch: branch, BaseCommit: from}
	if err := e.service().RecordInitiativeGit(t.Context(), 1, g); err != nil {
		t.Fatal(err)
	}

	change := ": " + from[:12] + ".." + to[:12] + "\n"
	want := "would merge M-1 into initiative branch " + branch + change + "would keep branch " + e.branch + "\ndry run: nothing changed\n"
	if out := e.mustRun("milestone", "merge", "M-1", "--dry-run"); out != want {
		t.Errorf("dry run = %q, want %q", out, want)
	}
	want = "merged M-1 into initiative branch " + branch + change + "branch " + e.branch + " kept\n"
	if out := e.mustRun("milestone", "merge", "M-1"); out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	if e.git("rev-parse", branch) != to || e.git("rev-parse", "main") != from || e.git("branch", "--show-current") != "main" {
		t.Error("only the initiative branch should move")
	}
	want = "M-1 is already merged into initiative branch " + branch + "\n"
	if out := e.mustRun("milestone", "merge", "M-1"); out != want {
		t.Errorf("second run = %q, want %q", out, want)
	}
	var res map[string]any
	e.mustJSON(&res, "milestone", "merge", "M-1")
	if res["base_is_initiative_branch"] != true || res["base_branch"] != branch || res["merged_recorded"] != false {
		t.Errorf("JSON = %v", res)
	}
}

func TestMilestoneMergeHelp(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	out := strings.Join(strings.Fields(e.mustRun("milestone", "merge", "--help")), " ")
	mustContain(t, out, "--dry-run", "--delete-branch", "never creates a merge commit", "never pushes", "left checked out", "initiative branch", names.Binary+" milestone reconcile")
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

// newMergeTaskEnv has one-off T-1 DONE and drift-clean on its branch, ahead of
// main, with main checked out.
func newMergeTaskEnv(t *testing.T) *mergeEnv {
	t.Helper()
	e := &mergeEnv{loopEnv: newLoopEnv(t, 0), branch: "ralph/t-1-fix-login"}
	id := e.oneOff("Fix login")
	if out, err := e.loop("--task", id); err != nil {
		t.Fatalf("loop: %v\n%s", err, out)
	}
	e.git("switch", "--quiet", "main")
	e.errOut.Reset()
	return e
}

func TestMilestoneMergeTaskID(t *testing.T) {
	t.Parallel()
	t.Run("text", func(t *testing.T) {
		t.Parallel()
		e := newMergeTaskEnv(t)
		from := e.git("rev-parse", "main")
		to := e.git("rev-parse", e.branch)
		out, err := e.run("milestone", "merge", "T-1")
		if err != nil {
			t.Fatalf("merge: %v\n%s", err, e.errOut)
		}
		want := "merged T-1 into main: " + from[:12] + ".." + to[:12] + "\nbranch " + e.branch + " kept\nrecorded as merged\n"
		if out != want {
			t.Errorf("output = %q, want %q", out, want)
		}
		if got := e.git("rev-parse", "main"); got != to {
			t.Errorf("main = %s, want %s", got, to)
		}
		e.noHiddenIDs("output", out)
		e.noHiddenIDs("error stream", e.errOut.String())

		out = e.mustRun("milestone", "merge", "T-1")
		if out != "T-1 is already merged into main\n" {
			t.Errorf("second run = %q", out)
		}
		e.noHiddenIDs("second run", out)
	})
	t.Run("json", func(t *testing.T) {
		t.Parallel()
		e := newMergeTaskEnv(t)
		var res map[string]any
		e.mustJSON(&res, "milestone", "merge", "T-1")
		if res["milestone"] != "T-1" || res["one_off"] != true || res["merged"] != true {
			t.Errorf("JSON = %v", res)
		}
		e.noHiddenIDs("JSON output", e.out.String())
		e.noHiddenIDs("error stream", e.errOut.String())
	})
	t.Run("dry run", func(t *testing.T) {
		t.Parallel()
		e := newMergeTaskEnv(t)
		before := e.git("rev-parse", "main")
		out := e.mustRun("milestone", "merge", "T-1", "--dry-run", "--delete-branch")
		mustContain(t, out, "would merge T-1 into main", "would delete branch "+e.branch, "dry run: nothing changed")
		e.noHiddenIDs("dry run", out)
		if after := e.git("rev-parse", "main"); after != before || e.git("branch", "--list", e.branch) == "" {
			t.Error("dry run changed the repository")
		}
	})
	t.Run("delete branch", func(t *testing.T) {
		t.Parallel()
		e := newMergeTaskEnv(t)
		out := e.mustRun("milestone", "merge", "T-1", "--delete-branch")
		mustContain(t, out, "\ndeleted branch "+e.branch+"\n")
		e.noHiddenIDs("output", out)
		if e.git("branch", "--list", e.branch) != "" {
			t.Error("branch should be gone")
		}
	})
}

func TestMilestoneMergeTaskOfRealMilestoneRefused(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	from := e.git("rev-parse", "main")
	_, err := e.run("milestone", "merge", "T-1")
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "M-1") {
		t.Errorf("err = %v, want ErrInvalid naming M-1", err)
	}
	if got := e.git("rev-parse", "main"); got != from {
		t.Errorf("main moved to %s", got)
	}
}

func TestMilestoneMergeHiddenMilestoneIDIsNotFound(t *testing.T) {
	t.Parallel()
	e := newMergeTaskEnv(t)
	for _, id := range []string{"M-2", "M-9"} {
		_, err := e.run("milestone", "merge", id)
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("merge %s: err = %v, want not found", id, err)
		}
	}
}

func TestMilestoneMergeTaskIDRecordsMerge(t *testing.T) {
	t.Parallel()
	t.Run("merged", func(t *testing.T) {
		t.Parallel()
		e := newMergeTaskEnv(t)
		var res map[string]any
		e.mustJSON(&res, "milestone", "merge", "T-1")
		if res["merged_recorded"] != true {
			t.Errorf("merged_recorded = %v, want true", res["merged_recorded"])
		}
		e.noHiddenIDs("JSON output", e.out.String())
	})
	t.Run("already merged", func(t *testing.T) {
		t.Parallel()
		e := newMergeTaskEnv(t)
		e.git("merge", "--quiet", "--ff-only", e.branch)
		want := "T-1 is already merged into main\nrecorded as merged\n"
		if out := e.mustRun("milestone", "merge", "T-1"); out != want {
			t.Errorf("first = %q, want %q", out, want)
		}
		if out := e.mustRun("milestone", "merge", "T-1"); out != "T-1 is already merged into main\n" {
			t.Errorf("second = %q", out)
		}
		e.noHiddenIDs("error stream", e.errOut.String())
	})
}
