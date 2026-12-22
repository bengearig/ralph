package basebranch

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
)

// stackedMilestone adds a DONE milestone whose branch starts at the initiative
// branch's tip, merges it into the initiative branch, and returns its task ID.
func (e *mergeEnv) stackedMilestone(t *testing.T, title string) string {
	t.Helper()
	id, task := e.newMilestone(t, title, "", doneSteps...)
	branch := "ralph/" + title
	base := e.rev(t, initiativeBranch)
	e.git(t, "switch", "--quiet", "-c", branch, initiativeBranch)
	e.commitFile(t, title+".txt")
	head := e.rev(t, "HEAD")
	e.git(t, "switch", "--quiet", "main")
	e.git(t, "branch", "--force", initiativeBranch, head)
	if err := e.svc.RecordTaskCommit(t.Context(), mustID(t, domain.KindTask, task), head); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RecordMilestoneGit(t.Context(), id, domain.MilestoneGit{Branch: branch, BaseCommit: base, HeadCommit: head}); err != nil {
		t.Fatal(err)
	}
	return task
}

// squash commits what ref adds to main as one commit naming tasks.
func (e *mergeEnv) squash(t *testing.T, ref string, tasks ...string) {
	t.Helper()
	trailers := make([]string, len(tasks))
	for i, task := range tasks {
		trailers[i] = drift.TrailerKey + ": " + task
	}
	e.git(t, "merge", "--quiet", "--squash", ref)
	e.git(t, "commit", "--quiet", "-m", "squash "+ref+"\n\n"+strings.Join(trailers, "\n"))
}

// commitlessMilestone adds a DONE milestone with no commits of its own, on a
// branch at the initiative branch's tip.
func (e *mergeEnv) commitlessMilestone(t *testing.T, title string) int64 {
	t.Helper()
	id, _ := e.newMilestone(t, title, "", doneSteps...)
	branch, tip := "ralph/"+title, e.rev(t, initiativeBranch)
	e.git(t, "branch", branch, tip)
	if err := e.svc.RecordMilestoneGit(t.Context(), id, domain.MilestoneGit{Branch: branch, BaseCommit: tip, HeadCommit: tip}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *mergeEnv) assertRetirable(t *testing.T, want bool, commitless ...int64) {
	t.Helper()
	got, ids, err := Retirable(t.Context(), e.svc, e.cfg, e.dir, e.iID, "refs/heads/main")
	if err != nil {
		t.Fatal(err)
	}
	if got != want || !slices.Equal(ids, commitless) {
		t.Errorf("Retirable = %t, %v, want %t, %v", got, ids, want, commitless)
	}
}

// squashedWithCommitless has M-1 and M-2 on the initiative branch, the
// commit-less M-3 after them, and the branch squashed into main.
func squashedWithCommitless(t *testing.T) (*mergeEnv, int64) {
	t.Helper()
	e := newInitiativeMergeEnv(t)
	e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
	second := e.stackedMilestone(t, "second")
	empty := e.commitlessMilestone(t, "empty")
	e.squash(t, initiativeBranch, "T-1", second)
	return e, empty
}

func TestRetirableCommitless(t *testing.T) {
	t.Parallel()
	t.Run("after merged milestones", func(t *testing.T) {
		t.Parallel()
		e, empty := squashedWithCommitless(t)
		e.assertRetirable(t, true, empty)
	})
	t.Run("already recorded", func(t *testing.T) {
		t.Parallel()
		e, empty := squashedWithCommitless(t)
		if _, err := e.svc.RecordMilestoneMerged(t.Context(), empty, recordTime); err != nil {
			t.Fatal(err)
		}
		e.assertRetirable(t, true)
	})
	t.Run("commit_per_task off", func(t *testing.T) {
		t.Parallel()
		e, _ := squashedWithCommitless(t)
		e.cfg.Loop.CommitPerTask = false
		e.assertRetirable(t, false)
	})
	t.Run("another milestone unmerged", func(t *testing.T) {
		t.Parallel()
		e := newInitiativeMergeEnv(t)
		e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
		e.stackedMilestone(t, "second")
		e.commitlessMilestone(t, "empty")
		e.squash(t, mergeBranch, "T-1")
		e.assertRetirable(t, false)
	})
	t.Run("alone", func(t *testing.T) {
		t.Parallel()
		e := newInitiativeMergeEnv(t)
		e.git(t, "switch", "--quiet", initiativeBranch)
		e.commitFile(t, "by-hand.txt")
		e.git(t, "switch", "--quiet", "main")
		e.commitlessMilestone(t, "empty")
		e.assertRetirable(t, false)
	})
	t.Run("before the branch had work", func(t *testing.T) {
		t.Parallel()
		e := newInitiativeMergeEnv(t)
		e.commitlessMilestone(t, "empty")
		e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
		e.squash(t, initiativeBranch, "T-1")
		e.assertRetirable(t, true)
	})
}

func (e *mergeEnv) drop(t *testing.T, force bool, record recordFunc) (DropResult, error) {
	t.Helper()
	return dropInitiativeBranch(t.Context(), e.svc, e.cfg, e.dir, e.iID, force, record)
}

var errRecord = errors.New("store is read-only")

func failRecording(context.Context, int64, time.Time) (bool, error) { return false, errRecord }

func TestDropRecordsCommitless(t *testing.T) {
	t.Parallel()
	for name, force := range map[string]bool{"plain": false, "forced": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _ := squashedWithCommitless(t)
			res, err := e.drop(t, force, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !res.Dropped || !slices.Equal(res.RecordedMerged, []string{"M-3"}) || len(res.Unmerged) != 0 || len(res.Warnings) != 0 {
				t.Errorf("result = %+v", res)
			}
			if e.mergedAt(t, "M-3") == "" || e.mergedEvents(t) != 1 || e.recordedBranch(t) != "" {
				t.Errorf("merged_at %q, %d events, record %q", e.mergedAt(t, "M-3"), e.mergedEvents(t), e.recordedBranch(t))
			}
		})
	}
}

func TestDropRecordsNothingUnlessRetirable(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(e *mergeEnv){
		"another milestone unmerged": func(*mergeEnv) {},
		"commit_per_task off":        func(e *mergeEnv) { e.cfg.Loop.CommitPerTask = false },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInitiativeMergeEnv(t)
			e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
			e.stackedMilestone(t, "second")
			e.commitlessMilestone(t, "empty")
			e.squash(t, mergeBranch, "T-1")
			prepare(e)
			if _, err := e.drop(t, false, nil); !errors.Is(err, errs.ErrNeedsHuman) {
				t.Fatalf("err = %v", err)
			}
			res, err := e.drop(t, true, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !res.Dropped || len(res.RecordedMerged) != 0 || !slices.Contains(res.Unmerged, "M-2") || e.mergedEvents(t) != 0 {
				t.Errorf("result = %+v, %d events", res, e.mergedEvents(t))
			}
		})
	}
}

func TestDropRecordFailure(t *testing.T) {
	t.Parallel()
	t.Run("plain", func(t *testing.T) {
		t.Parallel()
		e, _ := squashedWithCommitless(t)
		res, err := e.drop(t, false, failRecording)
		if !errors.Is(err, errRecord) || !strings.Contains(err.Error(), "M-3") || res.Dropped || e.recordedBranch(t) != initiativeBranch {
			t.Errorf("result = %+v, %v", res, err)
		}
	})
	t.Run("forced", func(t *testing.T) {
		t.Parallel()
		e, _ := squashedWithCommitless(t)
		res, err := e.drop(t, true, failRecording)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Dropped || len(res.RecordedMerged) != 0 || !slices.Equal(res.Unmerged, []string{"M-3"}) ||
			!slices.Equal(res.Warnings, []string{"could not record M-3 as merged: " + errRecord.Error()}) || e.recordedBranch(t) != "" {
			t.Errorf("result = %+v", res)
		}
	})
}

func TestDropJudgeFailure(t *testing.T) {
	t.Parallel()
	e, _ := squashedWithCommitless(t)
	e.cfg.Git.CommitTemplate = "{{"
	if res, err := e.drop(t, false, nil); err == nil || res.Dropped || e.recordedBranch(t) != initiativeBranch {
		t.Fatalf("plain: %+v, %v", res, err)
	}
	res, err := e.drop(t, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Dropped || e.mergedEvents(t) != 0 || !slices.ContainsFunc(res.Warnings, func(w string) bool {
		return strings.HasPrefix(w, "could not judge whether "+initiativeBranch+" is retirable: ")
	}) {
		t.Errorf("forced: %+v", res)
	}
}

func TestRetirable(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, e *mergeEnv)
		want    bool
	}{
		"unused branch": {func(*testing.T, *mergeEnv) {}, false},
		"only caught up with the base": {func(t *testing.T, e *mergeEnv) {
			e.commitFile(t, "mainline.txt")
			e.git(t, "branch", "--force", initiativeBranch, "main")
			g := domain.InitiativeGit{Branch: initiativeBranch, BaseCommit: e.rev(t, "main")}
			if err := e.svc.RecordInitiativeGit(t.Context(), e.iID, g); err != nil {
				t.Fatal(err)
			}
		}, false},
		"ancestor of the base": {func(t *testing.T, e *mergeEnv) {
			e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
			e.git(t, "merge", "--quiet", "--ff-only", initiativeBranch)
		}, true},
		"not yet in the base": {func(t *testing.T, e *mergeEnv) {
			e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
		}, false},
		"squash-merged milestones": {func(t *testing.T, e *mergeEnv) {
			e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
			second := e.stackedMilestone(t, "second")
			e.squash(t, initiativeBranch, "T-1", second)
		}, true},
		"one of two milestones merged": {func(t *testing.T, e *mergeEnv) {
			e.git(t, "branch", "--force", initiativeBranch, mergeBranch)
			e.stackedMilestone(t, "second")
			e.squash(t, mergeBranch, "T-1")
		}, false},
		"commits of no milestone": {func(t *testing.T, e *mergeEnv) {
			e.git(t, "switch", "--quiet", initiativeBranch)
			e.commitFile(t, "by-hand.txt")
			e.git(t, "switch", "--quiet", "main")
		}, false},
		"branch missing": {func(t *testing.T, e *mergeEnv) {
			e.git(t, "branch", "--quiet", "-D", initiativeBranch)
		}, false},
		"no record": {func(t *testing.T, e *mergeEnv) {
			if err := e.svc.ClearInitiativeGit(t.Context(), e.iID); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInitiativeMergeEnv(t)
			tc.prepare(t, e)
			e.assertRetirable(t, tc.want)
		})
	}
}
