package basebranch

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/service"
)

// newRetireEnv is newInitiativeMergeEnv with M-1 and a second milestone merged
// into the initiative branch, which is published; it returns the second's task.
func newRetireEnv(t *testing.T) (*mergeEnv, string) {
	t.Helper()
	e := newInitiativeMergeEnv(t)
	e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
	second := e.stackedMilestone(t, "second")
	e.git(t, "push", "--quiet", "origin", initiativeBranch)
	return e, second
}

// mergePullRequest merges the initiative branch into main on the remote, the
// way how says.
func (e *mergeEnv) mergePullRequest(t *testing.T, how, message string) {
	t.Helper()
	clone := t.TempDir()
	gitCmd(t, clone, "clone", "--quiet", "--branch", "main", e.origin, ".")
	source := "origin/" + initiativeBranch
	switch how {
	case "merge commit":
		gitCmd(t, clone, "merge", "--quiet", "--no-ff", "-m", "merge", source)
	case "fast-forward":
		gitCmd(t, clone, "merge", "--quiet", "--ff-only", source)
	case "squash":
		gitCmd(t, clone, "merge", "--quiet", "--squash", source)
		gitCmd(t, clone, "commit", "--quiet", "-m", message)
	}
	gitCmd(t, clone, "push", "--quiet", "origin", "main")
}

func squashMessage(tasks ...string) string {
	return "Single sign-on\n\n" + drift.TrailerKey + ": " + strings.Join(tasks, "\n"+drift.TrailerKey+": ")
}

func (e *mergeEnv) recordedBranch(t *testing.T) string {
	t.Helper()
	g, err := initiativeGit(t.Context(), e.svc, e.iID)
	if err != nil {
		t.Fatal(err)
	}
	return g.Branch
}

func retired(deleted bool) []RetiredBranch {
	return []RetiredBranch{{Initiative: "I-1", Branch: initiativeBranch, Deleted: deleted}}
}

func TestSyncRetiresMergedInitiativeBranch(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ how, message string }{
		"merge commit": {how: "merge commit"},
		"fast-forward": {how: "fast-forward"},
		"squash":       {"squash", squashMessage("T-1", "T-2")},
		"squash listing commit messages": {"squash",
			"Single sign-on\n\n* T-1: work\n\n" + drift.TrailerKey + ": T-1\n\n* add second.txt\n\n" + drift.TrailerKey + ": T-2"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, second := newRetireEnv(t)
			if second != "T-2" {
				t.Fatalf("second task = %s", second)
			}
			pr := domain.PullRequestRecord{Provider: "github", Namespace: "o", Repository: "r", Number: 7}
			if err := e.svc.RecordMilestonePullRequest(t.Context(), e.mID, pr); err != nil {
				t.Fatal(err)
			}
			e.mergePullRequest(t, tc.how, tc.message)

			res, err := e.sync(t, SyncOptions{Now: recordTime})
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{"M-1", "M-2"}; !reflect.DeepEqual(res.RecordedMerges, want) || len(res.Warnings) != 0 {
				t.Errorf("recorded %v, warnings %q", res.RecordedMerges, res.Warnings)
			}
			if !reflect.DeepEqual(res.RetiredBranches, retired(false)) {
				t.Errorf("retired = %+v", res.RetiredBranches)
			}
			if b := e.recordedBranch(t); b != "" || !e.branchExists(t, initiativeBranch) {
				t.Errorf("record %q, branch exists %t", b, e.branchExists(t, initiativeBranch))
			}
			m, err := e.svc.GetMilestone(t.Context(), e.mID)
			if err != nil || m.PullRequest == nil {
				t.Errorf("pull request record: %+v, %v", m.PullRequest, err)
			}

			res, err = e.sync(t, SyncOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.RecordedMerges) != 0 || res.RetiredBranches == nil || len(res.RetiredBranches) != 0 || e.mergedEvents(t) != 2 {
				t.Errorf("second sync: %+v, %d events", res, e.mergedEvents(t))
			}
		})
	}
}

func TestSyncRetiresWithoutFastForward(t *testing.T) {
	t.Parallel()
	for name, push := range map[string]bool{"current": true, "ahead": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _ := newRetireEnv(t)
			e.git(t, "merge", "--quiet", "--ff-only", initiativeBranch)
			if push {
				e.git(t, "push", "--quiet", "origin", "main")
			}
			res, err := e.sync(t, SyncOptions{DryRun: true})
			if err != nil || !reflect.DeepEqual(res.RetiredBranches, retired(false)) || e.recordedBranch(t) != initiativeBranch {
				t.Fatalf("dry run: %+v, %v", res, err)
			}
			res, err = e.sync(t, SyncOptions{})
			if err != nil || res.Synced || !reflect.DeepEqual(res.RetiredBranches, retired(false)) || e.recordedBranch(t) != "" {
				t.Errorf("sync: %+v, %v", res, err)
			}
		})
	}
}

func TestSyncKeepsInitiativeBranch(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(t *testing.T, e *mergeEnv){
		"partially merged": func(t *testing.T, e *mergeEnv) {
			e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
			e.stackedMilestone(t, "second")
			e.mergeOnRemote(t, map[string]string{mergeBranch: ""})
		},
		"fresh": func(t *testing.T, e *mergeEnv) { advanceRemote(t, e.origin, 1) },
		"caught up with the base": func(t *testing.T, e *mergeEnv) {
			advanceRemote(t, e.origin, 1)
			e.git(t, "fetch", "--quiet", "origin")
			e.git(t, "branch", "--force", initiativeBranch, "origin/main")
			g := domain.InitiativeGit{Branch: initiativeBranch, BaseCommit: e.rev(t, "origin/main")}
			if err := e.svc.RecordInitiativeGit(t.Context(), e.iID, g); err != nil {
				t.Fatal(err)
			}
		},
		"archived": func(t *testing.T, e *mergeEnv) {
			e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
			e.mergeOnRemote(t, map[string]string{mergeBranch: ""})
			if _, err := e.svc.ArchiveInitiative(t.Context(), e.iID, service.DocumentChoice{}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInitiativeMergeEnv(t)
			prepare(t, e)
			res, err := e.sync(t, SyncOptions{DeleteBranches: true})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.RetiredBranches) != 0 || e.recordedBranch(t) != initiativeBranch || !e.branchExists(t, initiativeBranch) {
				t.Errorf("result = %+v, record %q", res, e.recordedBranch(t))
			}
		})
	}
}

func TestSyncMissingInitiativeBranchWarns(t *testing.T) {
	t.Parallel()
	e := newInitiativeMergeEnv(t)
	e.git(t, "branch", "--quiet", "-D", initiativeBranch)
	res, err := e.sync(t, SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.RetiredBranches) != 0 || e.recordedBranch(t) != initiativeBranch ||
		len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], initiativeBranch+" of I-1 does not exist locally") {
		t.Errorf("result = %+v", res)
	}
}

func TestSyncRetireCheckFailureIsAWarning(t *testing.T) {
	t.Parallel()
	e := newInitiativeMergeEnv(t)
	e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
	e.stackedMilestone(t, "second")
	// Judging a branch the base does not contain needs each milestone's drift.
	e.cfg.Git.CommitTemplate = "{{"
	res, err := e.sync(t, SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.RetiredBranches) != 0 || e.recordedBranch(t) != initiativeBranch || !slices.ContainsFunc(res.Warnings, func(w string) bool {
		return strings.HasPrefix(w, "could not retire the initiative branch of I-1: ")
	}) {
		t.Errorf("result = %+v", res)
	}
}

func TestSyncDryRunRetiresNothing(t *testing.T) {
	t.Parallel()
	e, _ := newRetireEnv(t)
	e.mergePullRequest(t, "squash", squashMessage("T-1", "T-2"))
	before := e.snapshot(t)
	res, err := e.sync(t, SyncOptions{DryRun: true, DeleteBranches: true})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.RetiredBranches, retired(false)) || len(res.Warnings) != 0 {
		t.Errorf("result = %+v", res)
	}
	if after := e.snapshot(t); after != before || e.recordedBranch(t) != initiativeBranch || !e.branchExists(t, initiativeBranch) ||
		!e.branchExists(t, mergeBranch) || e.mergedEvents(t) != 0 {
		t.Error("dry run changed something")
	}
}

func TestSyncDeletesRetiredInitiativeBranch(t *testing.T) {
	t.Parallel()
	e, _ := newRetireEnv(t)
	e.mergePullRequest(t, "merge commit", "")
	res, err := e.sync(t, SyncOptions{DeleteBranches: true})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.RetiredBranches, retired(true)) || len(res.Warnings) != 0 || e.branchExists(t, initiativeBranch) {
		t.Errorf("result = %+v", res)
	}
	if len(res.NewlyMerged) != 2 || slices.ContainsFunc(res.NewlyMerged, func(m MergedMilestone) bool { return !m.BranchDeleted }) {
		t.Errorf("milestone branches = %+v", res.NewlyMerged)
	}
}

func TestSyncReportsRefusedInitiativeBranchDelete(t *testing.T) {
	t.Parallel()
	e, _ := newRetireEnv(t)
	e.mergePullRequest(t, "squash", squashMessage("T-1", "T-2"))
	res, err := e.sync(t, SyncOptions{DeleteBranches: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.RetiredBranches) != 1 {
		t.Fatalf("result = %+v", res)
	}
	b := res.RetiredBranches[0]
	if b.Deleted || b.DeleteError == "" || !e.branchExists(t, initiativeBranch) || e.recordedBranch(t) != "" ||
		!slices.Contains(res.Warnings, "kept branch "+initiativeBranch+": "+b.DeleteError) {
		t.Errorf("retired = %+v, warnings = %q", b, res.Warnings)
	}
}
