package basebranch

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
)

const initiativeBranch = "ralph/initiative/sso"

// newInitiativeMergeEnv is newMergeEnv with an initiative branch at main's tip,
// and main checked out.
func newInitiativeMergeEnv(t *testing.T) *mergeEnv {
	t.Helper()
	e := newMergeEnv(t)
	e.git(t, "branch", initiativeBranch, "main")
	g := domain.InitiativeGit{Branch: initiativeBranch, BaseCommit: e.base}
	if err := e.svc.RecordInitiativeGit(t.Context(), e.iID, g); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *mergeEnv) assertNotRecorded(t *testing.T, res MergeResult) {
	t.Helper()
	if res.MergedRecorded || e.mergedAt(t, "M-1") != "" || e.mergedEvents(t) != 0 {
		t.Errorf("recorded: result %+v, merged_at %q, %d events", res, e.mergedAt(t, "M-1"), e.mergedEvents(t))
	}
}

func TestMergeIntoInitiativeBranchLeavesCheckout(t *testing.T) {
	t.Parallel()
	for _, start := range []string{"main", "scratch", "detached"} {
		t.Run(start, func(t *testing.T) {
			t.Parallel()
			e := newInitiativeMergeEnv(t)
			switch start {
			case "scratch":
				e.git(t, "switch", "--quiet", "-c", "scratch")
			case "detached":
				e.git(t, "switch", "--quiet", "--detach")
			}
			before := e.snapshot(t)
			res, err := e.merge(t, MergeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !res.Merged || res.AlreadyMerged || !res.BaseIsInitiativeBranch || res.BaseBranch != initiativeBranch ||
				res.From != e.base || res.To != e.tip || len(res.Warnings) != 0 {
				t.Errorf("result = %+v", res)
			}
			if got := e.rev(t, initiativeBranch); got != e.tip {
				t.Errorf("%s = %s, want %s", initiativeBranch, got, e.tip)
			}
			if after := e.snapshot(t); after != before {
				t.Errorf("checkout changed from %+v to %+v", before, after)
			}
			if _, err := os.Stat(filepath.Join(e.dir, "work.txt")); !os.IsNotExist(err) {
				t.Errorf("work.txt in the work tree: %v", err)
			}
			e.assertNotRecorded(t, res)
		})
	}
}

func TestMergeIntoCheckedOutInitiativeBranchUpdatesTree(t *testing.T) {
	t.Parallel()
	e := newInitiativeMergeEnv(t)
	e.git(t, "switch", "--quiet", initiativeBranch)
	res, err := e.merge(t, MergeOptions{})
	if err != nil || !res.Merged {
		t.Fatalf("merge: %+v, %v", res, err)
	}
	if b := e.git(t, "branch", "--show-current"); b != initiativeBranch {
		t.Errorf("on %q, want %s", b, initiativeBranch)
	}
	if e.rev(t, "HEAD") != e.tip || e.rev(t, "main") != e.base {
		t.Errorf("HEAD %s, main %s", e.rev(t, "HEAD"), e.rev(t, "main"))
	}
	if _, err := os.Stat(filepath.Join(e.dir, "work.txt")); err != nil {
		t.Error(err)
	}
	if s := e.git(t, "status", "--porcelain"); s != "" {
		t.Errorf("status = %q", s)
	}
	e.assertNotRecorded(t, res)
}

func TestMergeIntoInitiativeBranchFailureLeavesStart(t *testing.T) {
	t.Parallel()
	for _, start := range []string{"main", initiativeBranch} {
		t.Run(start, func(t *testing.T) {
			t.Parallel()
			e := newInitiativeMergeEnv(t)
			e.git(t, "switch", "--quiet", start)
			before := e.snapshot(t)
			lock := filepath.Join(e.dir, ".git", "refs", "heads", filepath.FromSlash(initiativeBranch)+".lock")
			if err := os.WriteFile(lock, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			res, err := e.merge(t, MergeOptions{DeleteBranch: true})
			if err == nil || res.Merged || res.BranchDeleted {
				t.Fatalf("merge: %+v, %v", res, err)
			}
			if err := os.Remove(lock); err != nil {
				t.Fatal(err)
			}
			if after := e.snapshot(t); after != before {
				t.Errorf("state changed from %+v to %+v", before, after)
			}
			if got := e.rev(t, initiativeBranch); got != e.base {
				t.Errorf("%s moved to %s", initiativeBranch, got)
			}
		})
	}
}

func TestMergeIntoInitiativeBranchDryRun(t *testing.T) {
	t.Parallel()
	e := newInitiativeMergeEnv(t)
	before := e.snapshot(t)
	res, err := e.merge(t, MergeOptions{DryRun: true, DeleteBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.DryRun || res.Merged || res.BranchDeleted || !res.BaseIsInitiativeBranch || res.From != e.base || res.To != e.tip {
		t.Errorf("result = %+v", res)
	}
	if after := e.snapshot(t); after != before || e.rev(t, initiativeBranch) != e.base || e.git(t, "branch", "--list", mergeBranch) == "" {
		t.Error("dry run changed the repository")
	}
	e.assertNotRecorded(t, res)
}

func TestMergeRefusesInitiativeBranchInAnotherWorktree(t *testing.T) {
	t.Parallel()
	for name, opts := range map[string]MergeOptions{"merge": {}, "dry run": {DryRun: true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInitiativeMergeEnv(t)
			e.git(t, "worktree", "add", "--quiet", filepath.Join(t.TempDir(), "wt"), initiativeBranch)
			e.assertRefusal(t, opts, true, initiativeBranch, "checked out in another work tree")
			if got := e.rev(t, initiativeBranch); got != e.base {
				t.Errorf("%s moved to %s", initiativeBranch, got)
			}
		})
	}
}

func TestMergeRefusesAdvancedInitiativeBranch(t *testing.T) {
	t.Parallel()
	e := newInitiativeMergeEnv(t)
	e.git(t, "switch", "--quiet", initiativeBranch)
	e.commitFile(t, "other.txt")
	e.git(t, "switch", "--quiet", "main")
	e.assertRefusal(t, MergeOptions{}, true, initiativeBranch+" has commits that "+mergeBranch+" lacks", "rebase the branch onto "+initiativeBranch)
}

func TestMergeAlreadyInInitiativeBranch(t *testing.T) {
	t.Parallel()
	for name, opts := range map[string]MergeOptions{"merge": {DeleteBranch: true}, "dry run": {DryRun: true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInitiativeMergeEnv(t)
			e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
			before := e.snapshot(t)
			res, err := e.merge(t, opts)
			if err != nil {
				t.Fatal(err)
			}
			if !res.AlreadyMerged || res.Merged || res.BranchDeleted || !res.BaseIsInitiativeBranch || res.BaseBranch != initiativeBranch || len(res.Warnings) != 0 {
				t.Errorf("result = %+v", res)
			}
			if after := e.snapshot(t); after != before || e.git(t, "branch", "--list", mergeBranch) == "" {
				t.Error("the repository changed")
			}
			e.assertNotRecorded(t, res)
		})
	}
}

func TestMergeAlreadyInRepositoryBaseRecordsIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// inInitiative also puts the work on the initiative branch.
		inInitiative bool
		base         string
	}{
		{"both", true, initiativeBranch},
		{"repository base only", false, "main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newInitiativeMergeEnv(t)
			e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
			if tc.inInitiative {
				e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
			}
			res, err := e.merge(t, MergeOptions{Now: recordTime})
			if err != nil {
				t.Fatal(err)
			}
			if !res.AlreadyMerged || !res.MergedRecorded || res.BaseBranch != tc.base || res.BaseIsInitiativeBranch != tc.inInitiative {
				t.Errorf("result = %+v", res)
			}
			if e.mergedAt(t, "M-1") == "" || e.mergedEvents(t) != 1 {
				t.Errorf("merged_at %q, %d events", e.mergedAt(t, "M-1"), e.mergedEvents(t))
			}
		})
	}
}

func TestMergeIntoInitiativeBranchDeleteBranch(t *testing.T) {
	t.Parallel()
	e := newInitiativeMergeEnv(t)
	// main, checked out, lacks the work, so git's safe delete would refuse.
	res, err := e.merge(t, MergeOptions{DeleteBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Merged || !res.BranchDeleted || len(res.Warnings) != 0 {
		t.Errorf("result = %+v", res)
	}
	if e.git(t, "branch", "--list", mergeBranch) != "" {
		t.Error("branch should be gone")
	}
	again, err := e.merge(t, MergeOptions{})
	if err != nil || !again.AlreadyMerged {
		t.Errorf("second merge: %+v, %v", again, err)
	}
}

func TestMergeIntoInitiativeBranchDeleteRefusedWarns(t *testing.T) {
	t.Parallel()
	e := newInitiativeMergeEnv(t)
	e.git(t, "worktree", "add", "--quiet", filepath.Join(t.TempDir(), "wt"), mergeBranch)
	res, err := e.merge(t, MergeOptions{DeleteBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Merged || res.BranchDeleted || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "branch "+mergeBranch+" was kept: ") {
		t.Errorf("result = %+v", res)
	}
	if e.git(t, "branch", "--list", mergeBranch) == "" {
		t.Error("branch should remain")
	}
}

func TestSyncRecordsInitiativeMergesOnlyInRepositoryBase(t *testing.T) {
	t.Parallel()
	for name, opts := range map[string]MergeOptions{"branch kept": {}, "branch deleted": {DeleteBranch: true}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInitiativeMergeEnv(t)
			if res, err := e.merge(t, opts); err != nil || !res.Merged {
				t.Fatalf("merge: %+v, %v", res, err)
			}
			res, err := e.sync(t, SyncOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.RecordedMerges) != 0 || e.mergedEvents(t) != 0 || e.mergedAt(t, "M-1") != "" {
				t.Errorf("recorded %v before the base had the work", res.RecordedMerges)
			}

			e.git(t, "push", "--quiet", "origin", initiativeBranch+":main")
			res, err = e.sync(t, SyncOptions{Now: recordTime})
			if err != nil {
				t.Fatal(err)
			}
			if !res.Synced || !reflect.DeepEqual(res.RecordedMerges, []string{"M-1"}) || len(res.Warnings) != 0 {
				t.Errorf("result = %+v", res)
			}
			res, err = e.sync(t, SyncOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.RecordedMerges) != 0 || e.mergedEvents(t) != 1 {
				t.Errorf("recorded %v again, %d events", res.RecordedMerges, e.mergedEvents(t))
			}
		})
	}
}
