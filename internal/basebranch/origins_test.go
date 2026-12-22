package basebranch

import (
	"reflect"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

const (
	theirFirst  = 41
	theirSecond = 42
)

func (e *mergeEnv) twoDoneTasks(t *testing.T) (first, second int64) {
	t.Helper()
	e.addTask(t, domain.StatusDone, "")
	tasks, err := e.svc.ListTasks(t.Context(), service.TaskFilter{MilestoneID: e.mID})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 {
		t.Fatalf("tasks = %+v", tasks)
	}
	return mustID(t, domain.KindTask, tasks[0].ID), mustID(t, domain.KindTask, tasks[1].ID)
}

func (e *mergeEnv) originID(t *testing.T, taskID, display int64) {
	t.Helper()
	err := e.st.SaveOriginIDs(t.Context(), []store.OriginID{
		{Kind: domain.KindTask, EntityID: taskID, StoreID: "k7q2", Display: display},
	})
	if err != nil {
		t.Fatal(err)
	}
}

// commitNaming commits work that differs from the milestone branch's, so that
// only its trailer can attribute it.
func commitNaming(t *testing.T, dir, name string, display int64) {
	t.Helper()
	writeFile(t, dir, name)
	gitCmd(t, dir, "add", name)
	gitCmd(t, dir, "commit", "--quiet", "-m", "work in "+name+"\n\n"+drift.TrailerKey+": "+domain.FormatID(domain.KindTask, display))
}

func TestSyncRecognisesMergeByOriginIDs(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	first, second := e.twoDoneTasks(t)
	clone := t.TempDir()
	gitCmd(t, clone, "clone", "--quiet", "--branch", "main", e.origin, ".")
	commitNaming(t, clone, "theirs-first.txt", theirFirst)
	commitNaming(t, clone, "theirs-second.txt", theirSecond)
	gitCmd(t, clone, "push", "--quiet", "origin", "main")

	e.originID(t, first, theirFirst)
	res, err := e.sync(t, SyncOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.NewlyMerged) != 0 || len(res.Warnings) != 0 {
		t.Fatalf("with a task unmatched: %+v", res)
	}

	e.originID(t, second, theirSecond)
	res, err = e.sync(t, SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []MergedMilestone{{ID: "M-1", Branch: mergeBranch, BranchExists: true, MergedBy: drift.MergedByTasks}}
	if !res.Synced || len(res.Warnings) != 0 || !reflect.DeepEqual(res.NewlyMerged, want) || !reflect.DeepEqual(res.RecordedMerges, []string{"M-1"}) {
		t.Fatalf("result = %+v", res)
	}
	if e.mergedAt(t, "M-1") == "" {
		t.Error("M-1 has no merged_at")
	}
}

func TestMergeDetectionByOriginIDs(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	first, second := e.twoDoneTasks(t)
	commitNaming(t, e.dir, "theirs-first.txt", theirFirst)
	commitNaming(t, e.dir, "theirs-second.txt", theirSecond)

	e.originID(t, first, theirFirst)
	e.assertRefusal(t, MergeOptions{}, true, "rebase")

	e.originID(t, second, theirSecond)
	before := e.snapshot(t)
	res, err := e.merge(t, MergeOptions{DeleteBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.AlreadyMerged || !res.MergedRecorded || res.Merged || res.BranchDeleted || len(res.Warnings) != 0 {
		t.Errorf("result = %+v", res)
	}
	if after := e.snapshot(t); after != before {
		t.Errorf("state changed from %+v to %+v", before, after)
	}
	if !e.branchExists(t, mergeBranch) || e.mergedAt(t, "M-1") == "" {
		t.Errorf("branch exists = %t, merged_at = %q", e.branchExists(t, mergeBranch), e.mergedAt(t, "M-1"))
	}
}
