package basebranch

import (
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/gitnaming"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

type oneOffMergeEnv struct {
	*mergeEnv
	work   service.Work
	branch string
}

// newOneOffMergeEnv adds a one-off task whose branch sits at the milestone
// branch's tip, and points the environment at the one-off's hidden milestone.
func newOneOffMergeEnv(t *testing.T, done bool) *oneOffMergeEnv {
	t.Helper()
	e := newMergeEnv(t)
	ctx := t.Context()
	svc := e.svc.WithImplicit()
	tv, err := svc.CreateOneOff(ctx, service.OneOffInput{Title: "Fix login", Description: "d", AcceptanceCriteria: "c"})
	if err != nil {
		t.Fatal(err)
	}
	tid := mustID(t, domain.KindTask, tv.ID)
	work, err := svc.ResolveWork(ctx, tv.ID)
	if err != nil {
		t.Fatal(err)
	}
	iRef, mRef := work.NamingRefs()
	branch, err := gitnaming.LookupMilestoneBranch(ctx, svc, e.cfg.Git.BranchTemplate, iRef, mRef, "")
	if err != nil {
		t.Fatal(err)
	}
	e.git(t, "branch", branch, mergeBranch)
	steps := []domain.Status{domain.StatusInProgress}
	if done {
		steps = append(steps, domain.StatusDone)
	}
	for _, s := range steps {
		if _, err := svc.SetTaskStatus(ctx, tid, s, "r"); err != nil {
			t.Fatal(err)
		}
	}
	if done {
		if err := svc.RecordTaskCommit(ctx, tid, e.tip); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.RecordMilestoneGit(ctx, work.MilestoneID, domain.MilestoneGit{Branch: branch, BaseCommit: e.base, HeadCommit: e.tip}); err != nil {
		t.Fatal(err)
	}
	e.svc, e.mID = svc, work.MilestoneID
	return &oneOffMergeEnv{mergeEnv: e, work: work, branch: branch}
}

func TestMergeOneOff(t *testing.T) {
	t.Parallel()
	e := newOneOffMergeEnv(t, true)
	res, err := e.merge(t, MergeOptions{DeleteBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Milestone != e.work.DisplayID || !res.OneOff || !res.Merged || !res.BranchDeleted || res.Branch != e.branch || res.To != e.tip {
		t.Errorf("result = %+v", res)
	}
	if got := e.git(t, "rev-parse", "main"); got != e.tip {
		t.Errorf("main = %s, want %s", got, e.tip)
	}
	if e.git(t, "branch", "--list", e.branch) != "" {
		t.Error("branch should be gone")
	}
}

func TestMergeOneOffNotDone(t *testing.T) {
	t.Parallel()
	e := newOneOffMergeEnv(t, false)
	want := e.work.DisplayID + " is IN_PROGRESS, not DONE; only a finished one-off can be merged"
	e.assertRefusal(t, MergeOptions{}, true, want)
}

func TestMergeOneOffAlreadyMerged(t *testing.T) {
	t.Parallel()
	e := newOneOffMergeEnv(t, true)
	e.git(t, "merge", "--quiet", "--ff-only", e.branch)
	res, err := e.merge(t, MergeOptions{DeleteBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.AlreadyMerged || res.Merged || res.BranchDeleted || !res.OneOff || res.Milestone != e.work.DisplayID {
		t.Errorf("result = %+v", res)
	}
}

func TestMergeOneOffDriftHint(t *testing.T) {
	t.Parallel()
	e := newOneOffMergeEnv(t, true)
	e.git(t, "switch", "--quiet", e.branch)
	e.commitFile(t, "extra.txt")
	e.git(t, "switch", "--quiet", "main")
	hint := names.Binary + " milestone reconcile " + e.work.DisplayID
	before := e.snapshot(t)
	_, err := e.merge(t, MergeOptions{})
	if err == nil || !strings.HasSuffix(err.Error(), hint) {
		t.Fatalf("err = %v, want it to end with %q", err, hint)
	}
	if strings.Contains(err.Error(), "M-") || strings.Contains(err.Error(), "I-") {
		t.Errorf("err names a hidden ID: %v", err)
	}
	if after := e.snapshot(t); after != before {
		t.Errorf("state changed from %+v to %+v", before, after)
	}
}

func TestMergeRealMilestoneMessagesUnchanged(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.addTask(t, domain.StatusTodo, "")
	e.assertRefusal(t, MergeOptions{}, true, "M-1 is IN_PROGRESS, not DONE; only a finished milestone can be merged")

	d := newMergeEnv(t)
	d.git(t, "switch", "--quiet", mergeBranch)
	d.commitFile(t, "extra.txt")
	d.git(t, "switch", "--quiet", "main")
	d.assertRefusal(t, MergeOptions{}, true, names.Binary+" milestone reconcile M-1")
}
