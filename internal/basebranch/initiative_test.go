package basebranch

import (
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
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

func (e *mergeEnv) assertRetirable(t *testing.T, want bool) {
	t.Helper()
	got, err := Retirable(t.Context(), e.svc, e.cfg, e.dir, e.iID, "refs/heads/main")
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("Retirable = %t, want %t", got, want)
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
