package basebranch

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/service"
)

var doneSteps = []domain.Status{domain.StatusTodo, domain.StatusInProgress, domain.StatusDone}

func (e *mergeEnv) sync(t *testing.T, opts SyncOptions) (SyncResult, error) {
	t.Helper()
	return Sync(t.Context(), e.svc, e.cfg, e.dir, opts)
}

func (e *mergeEnv) rev(t *testing.T, ref string) string {
	t.Helper()
	return e.git(t, "rev-parse", ref)
}

func (e *mergeEnv) branchExists(t *testing.T, name string) bool {
	t.Helper()
	return e.git(t, "branch", "--list", name) != ""
}

// advanceRemote adds n commits to main on the bare remote through a clone.
func advanceRemote(t *testing.T, bare string, n int) {
	t.Helper()
	clone := t.TempDir()
	gitCmd(t, clone, "clone", "--quiet", "--branch", "main", bare, ".")
	for i := range n {
		name := "remote-" + string(rune('a'+i)) + ".txt"
		writeFile(t, clone, name)
		gitCmd(t, clone, "add", name)
		gitCmd(t, clone, "commit", "--quiet", "-m", "remote "+name)
	}
	gitCmd(t, clone, "push", "--quiet", "origin", "main")
}

func TestSyncBehindNotCheckedOut(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.git(t, "switch", "--quiet", "-c", "work")
	advanceRemote(t, e.origin, 2)
	from := e.rev(t, "main")
	res, err := e.sync(t, SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	remote := e.rev(t, "origin/main")
	if res.State != git.BaseBehind || res.Behind != 2 || res.Ahead != 0 || !res.Synced || res.DryRun || res.From != from || res.To != remote || res.Remote != "origin" || res.BaseBranch != "main" || res.Warnings == nil {
		t.Fatalf("result = %+v", res)
	}
	if got := e.rev(t, "main"); got != remote {
		t.Errorf("main = %s, want %s", got, remote)
	}
	if got := e.git(t, "branch", "--show-current"); got != "work" {
		t.Errorf("on %q, want work", got)
	}
	if got := e.git(t, "rev-list", "--merges", from+".."+remote); got != "" {
		t.Errorf("merge commits: %s", got)
	}
}

func TestSyncBehindCheckedOut(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	advanceRemote(t, e.origin, 1)
	tree := e.git(t, "status", "--porcelain")
	res, err := e.sync(t, SyncOptions{})
	if err != nil || !res.Synced || res.Behind != 1 || res.From == res.To {
		t.Fatalf("%+v, %v", res, err)
	}
	if got, want := e.rev(t, "HEAD"), e.rev(t, "origin/main"); got != want {
		t.Errorf("HEAD = %s, want %s", got, want)
	}
	if got := e.git(t, "status", "--porcelain"); got != tree {
		t.Errorf("tree: %s", got)
	}
	if got := e.git(t, "rev-list", "--merges", res.From+".."+res.To); got != "" {
		t.Errorf("merge commits: %s", got)
	}
}

func TestSyncCurrent(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	before := e.rev(t, "main")
	res, err := e.sync(t, SyncOptions{})
	if err != nil || res.State != git.BaseCurrent || res.Synced || res.From != before || res.To != before || len(res.Warnings) != 0 {
		t.Fatalf("%+v, %v", res, err)
	}
}

func TestSyncAhead(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.commitFile(t, "ahead.txt")
	before, remoteBefore := e.rev(t, "main"), e.rev(t, "origin/main")
	res, err := e.sync(t, SyncOptions{})
	if err != nil || res.State != git.BaseAhead || res.Ahead != 1 || res.Synced || res.To != before {
		t.Fatalf("%+v, %v", res, err)
	}
	if len(res.Warnings) != 1 || res.Warnings[0] != "main is 1 commit(s) ahead of origin/main; nothing to sync" {
		t.Errorf("warnings = %v", res.Warnings)
	}
	if got := e.rev(t, "main"); got != before {
		t.Errorf("main moved to %s", got)
	}
	if got := e.git(t, "ls-remote", "origin", "refs/heads/main"); !strings.HasPrefix(got, remoteBefore) {
		t.Errorf("remote changed: %s", got)
	}
}

func TestSyncRefusals(t *testing.T) {
	t.Parallel()
	t.Run("diverged", func(t *testing.T) {
		t.Parallel()
		for _, dry := range []bool{false, true} {
			e := newMergeEnv(t)
			advanceRemote(t, e.origin, 2)
			e.commitFile(t, "local.txt")
			before := e.rev(t, "main")
			_, err := e.sync(t, SyncOptions{DryRun: dry})
			want := "local main and origin/main have diverged (1 ahead, 2 behind); sync only fast-forwards, so reconcile them by hand, for example git pull --rebase origin main"
			if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), want) {
				t.Fatalf("dry=%v: err = %v", dry, err)
			}
			if got := e.rev(t, "main"); got != before {
				t.Errorf("main moved to %s", got)
			}
		}
	})
	t.Run("dirty checked-out base", func(t *testing.T) {
		t.Parallel()
		for _, dry := range []bool{false, true} {
			e := newMergeEnv(t)
			advanceRemote(t, e.origin, 1)
			writeFile(t, e.dir, "wip.txt")
			if err := os.WriteFile(filepath.Join(e.dir, "README.md"), []byte("changed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			e.git(t, "add", "README.md")
			before, tree := e.rev(t, "main"), e.git(t, "status", "--porcelain")
			res, err := e.sync(t, SyncOptions{DryRun: dry})
			if dry {
				if err != nil || res.Synced {
					t.Fatalf("dry run: %+v, %v", res, err)
				}
			} else if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "could not fast-forward main") {
				t.Fatalf("err = %v", err)
			}
			if got := e.rev(t, "main"); got != before {
				t.Errorf("main moved to %s", got)
			}
			if got := e.git(t, "status", "--porcelain"); got != tree {
				t.Errorf("tree changed: %s", got)
			}
		}
	})
	t.Run("fetch failure", func(t *testing.T) {
		t.Parallel()
		for _, dry := range []bool{false, true} {
			e := newMergeEnv(t)
			e.cfg.Git.Remote = "nowhere"
			if _, err := e.sync(t, SyncOptions{DryRun: dry}); !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "could not fetch nowhere/main") {
				t.Errorf("unknown remote: %v", err)
			}
			e.cfg.Git.Remote = "origin"
			absent := "absent"
			if _, err := e.svc.UpdateRepository(t.Context(), e.repoID, service.RepositoryPatch{BaseBranch: &absent}); err != nil {
				t.Fatal(err)
			}
			if _, err := e.sync(t, SyncOptions{DryRun: dry}); !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "could not fetch origin/absent") {
				t.Errorf("missing branch: %v", err)
			}
		}
	})
	t.Run("missing local base", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		e.git(t, "switch", "--quiet", "-c", "work")
		e.git(t, "branch", "-D", "main")
		_, err := e.sync(t, SyncOptions{})
		if err == nil || errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "base branch main does not exist locally; create it with git before syncing") {
			t.Fatalf("err = %v", err)
		}
		if e.branchExists(t, "main") {
			t.Error("sync created the branch")
		}
	})
}

func TestSyncRefusesHeldLock(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	advanceRemote(t, e.origin, 1)
	trackingBefore := e.rev(t, "origin/main")
	if err := os.MkdirAll(filepath.Dir(config.LoopLockPath(e.dir, e.cfg)), 0o755); err != nil {
		t.Fatal(err)
	}
	lock, err := looplock.Acquire(config.LoopLockPath(e.dir, e.cfg), "milestone M-9")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	_, err = e.sync(t, SyncOptions{})
	if err == nil || errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "M-9") || !strings.Contains(err.Error(), "pid") || !strings.Contains(err.Error(), config.LoopLockPath(e.dir, e.cfg)) {
		t.Fatalf("err = %v", err)
	}
	if got := e.rev(t, "origin/main"); got != trackingBefore {
		t.Errorf("remote-tracking ref moved to %s", got)
	}
}

func TestSyncDryRunBehind(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	advanceRemote(t, e.origin, 2)
	before, trackingBefore := e.rev(t, "main"), e.rev(t, "origin/main")
	tree := e.git(t, "status", "--porcelain")
	res, err := e.sync(t, SyncOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	tracking := e.rev(t, "origin/main")
	if tracking == trackingBefore {
		t.Error("the fetch should update the remote-tracking ref")
	}
	if !res.DryRun || res.Synced || res.State != git.BaseBehind || res.Behind != 2 || res.From != before || res.To != tracking {
		t.Fatalf("result = %+v", res)
	}
	if got := e.rev(t, "main"); got != before {
		t.Errorf("main moved to %s", got)
	}
	if got := e.git(t, "status", "--porcelain"); got != tree {
		t.Errorf("tree: %s", got)
	}
}

// mergeOnRemote publishes the local branches to the bare remote and, through a
// clone, merges each into main there: an ordinary merge, or a squash commit
// that carries the given trailer lines.
func (e *mergeEnv) mergeOnRemote(t *testing.T, merges map[string]string) {
	t.Helper()
	clone := t.TempDir()
	gitCmd(t, clone, "clone", "--quiet", e.origin, ".")
	branches := make([]string, 0, len(merges))
	for b := range merges {
		branches = append(branches, b)
	}
	slices.Sort(branches)
	for _, b := range branches {
		e.git(t, "push", "--quiet", "origin", "refs/heads/"+b+":refs/heads/"+b)
		gitCmd(t, clone, "fetch", "--quiet", "origin", b)
		if trailer := merges[b]; trailer != "" {
			gitCmd(t, clone, "merge", "--squash", "FETCH_HEAD")
			gitCmd(t, clone, "commit", "--quiet", "-m", "squash "+b+"\n\n"+trailer)
		} else {
			gitCmd(t, clone, "merge", "--quiet", "--no-ff", "-m", "merge "+b, "FETCH_HEAD")
		}
	}
	gitCmd(t, clone, "push", "--quiet", "origin", "main")
}

// newMilestone creates a milestone with one task driven through steps, on a
// branch with one commit beyond main when branch is not empty.
func (e *mergeEnv) newMilestone(t *testing.T, title, branch string, steps ...domain.Status) (int64, string) {
	t.Helper()
	return e.newMilestoneIn(t, e.iID, title, branch, steps...)
}

func (e *mergeEnv) newMilestoneIn(t *testing.T, iID int64, title, branch string, steps ...domain.Status) (int64, string) {
	t.Helper()
	ctx := t.Context()
	m, err := e.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: iID, Title: title})
	if err != nil {
		t.Fatal(err)
	}
	id := mustID(t, domain.KindMilestone, m.ID)
	tv, err := e.svc.CreateTask(ctx, service.TaskInput{MilestoneID: id, Title: title + " task", Description: "d", AcceptanceCriteria: "c"})
	if err != nil {
		t.Fatal(err)
	}
	tid := mustID(t, domain.KindTask, tv.ID)
	for _, s := range steps {
		if _, err := e.svc.SetTaskStatus(ctx, tid, s, "r"); err != nil {
			t.Fatal(err)
		}
	}
	if branch != "" {
		base := e.rev(t, "main")
		e.git(t, "switch", "--quiet", "-c", branch)
		e.commitFile(t, branch[strings.LastIndex(branch, "/")+1:]+".txt")
		head := e.rev(t, "HEAD")
		e.git(t, "switch", "--quiet", "main")
		if err := e.svc.RecordMilestoneGit(ctx, id, domain.MilestoneGit{Branch: branch, BaseCommit: base, HeadCommit: head}); err != nil {
			t.Fatal(err)
		}
	}
	return id, tv.ID
}

// newMergedEnv sets up milestones around a sync: M-1 merged on the remote by
// an ordinary merge, M-2 by squash, M-3 merged before the sync, and M-4 DONE
// but unmerged; M-5 is not DONE, M-6 is cancelled, and M-7 is in an archived
// initiative, all three merged on the remote.
func newMergedEnv(t *testing.T) *mergeEnv {
	t.Helper()
	e := newMergeEnv(t)
	ctx := t.Context()
	_, squashTask := e.newMilestone(t, "squashed", "ralph/squashed", doneSteps...)
	e.newMilestone(t, "premerged", "ralph/premerged", doneSteps...)
	e.git(t, "merge", "--quiet", "--no-ff", "-m", "merge premerged", "ralph/premerged")
	e.newMilestone(t, "unmerged", "ralph/unmerged", doneSteps...)
	e.newMilestone(t, "open", "ralph/open", domain.StatusTodo)
	e.newMilestone(t, "cancelled", "ralph/cancelled", domain.StatusCancelled)

	i, err := e.svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Old"})
	if err != nil {
		t.Fatal(err)
	}
	oldID := mustID(t, domain.KindInitiative, i.ID)
	e.newMilestoneIn(t, oldID, "archived", "ralph/archived", doneSteps...)
	if _, err := e.svc.ArchiveInitiative(ctx, oldID, service.DocumentChoice{None: true}); err != nil {
		t.Fatal(err)
	}

	e.mergeOnRemote(t, map[string]string{
		mergeBranch: "", "ralph/squashed": drift.TrailerKey + ": " + squashTask,
		"ralph/open": "", "ralph/cancelled": "", "ralph/archived": "",
	})
	return e
}

func wantMerged() []MergedMilestone {
	return []MergedMilestone{
		{ID: "M-1", Branch: mergeBranch, BranchExists: true, MergedBy: drift.MergedByAncestry},
		{ID: "M-2", Branch: "ralph/squashed", BranchExists: true, MergedBy: drift.MergedByTasks},
	}
}

func TestSyncReportsNewlyMerged(t *testing.T) {
	t.Parallel()
	e := newMergedEnv(t)
	res, err := e.sync(t, SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Synced || len(res.Warnings) != 0 || !reflect.DeepEqual(res.NewlyMerged, wantMerged()) {
		t.Fatalf("result = %+v", res)
	}
}

func TestSyncDryRunReportsNewlyMerged(t *testing.T) {
	t.Parallel()
	e := newMergedEnv(t)
	before := e.rev(t, "main")
	res, err := e.sync(t, SyncOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Synced || len(res.Warnings) != 0 || !reflect.DeepEqual(res.NewlyMerged, wantMerged()) {
		t.Fatalf("result = %+v", res)
	}
	if got := e.rev(t, "main"); got != before {
		t.Errorf("main moved to %s", got)
	}
}

func TestSyncNewlyMergedDeletedBranch(t *testing.T) {
	t.Parallel()
	e := newMergedEnv(t)
	e.git(t, "branch", "-D", mergeBranch)
	res, err := e.sync(t, SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := wantMerged()
	want[0].BranchExists = false
	if len(res.Warnings) != 0 || !reflect.DeepEqual(res.NewlyMerged, want) {
		t.Fatalf("result = %+v", res)
	}
}

func TestSyncNewlyMergedIndependentOfCheckout(t *testing.T) {
	t.Parallel()
	e := newMergedEnv(t)
	e.git(t, "switch", "--quiet", "ralph/unmerged")
	res, err := e.sync(t, SyncOptions{})
	if err != nil || !reflect.DeepEqual(res.NewlyMerged, wantMerged()) {
		t.Fatalf("%+v, %v", res, err)
	}
}

func TestSyncNoReportWithoutSync(t *testing.T) {
	t.Parallel()
	t.Run("current", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		res, err := e.sync(t, SyncOptions{})
		if err != nil || res.NewlyMerged == nil || len(res.NewlyMerged) != 0 {
			t.Fatalf("%+v, %v", res, err)
		}
	})
	t.Run("ahead", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		e.commitFile(t, "ahead.txt")
		res, err := e.sync(t, SyncOptions{})
		if err != nil || res.NewlyMerged == nil || len(res.NewlyMerged) != 0 {
			t.Fatalf("%+v, %v", res, err)
		}
	})
	t.Run("refusal", func(t *testing.T) {
		t.Parallel()
		e := newMergedEnv(t)
		e.commitFile(t, "local.txt")
		res, err := e.sync(t, SyncOptions{})
		if !errors.Is(err, errs.ErrNeedsHuman) || res.NewlyMerged == nil || len(res.NewlyMerged) != 0 {
			t.Fatalf("%+v, %v", res, err)
		}
	})
}

func TestNewlyMergedSkipsFailingMilestone(t *testing.T) {
	t.Parallel()
	e := newMergedEnv(t)
	from := e.rev(t, "main")
	e.git(t, "fetch", "--quiet", "origin", "main")
	to := e.rev(t, "origin/main")
	e.newMilestone(t, "broken", "ralph/broken", doneSteps...)
	tip := e.rev(t, "ralph/broken")
	object := filepath.Join(e.dir, ".git", "objects", tip[:2], tip[2:])
	if err := os.Chmod(object, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(object, []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, warnings, err := NewlyMerged(t.Context(), e.svc, e.cfg, e.dir, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, wantMerged()) {
		t.Errorf("merged = %+v", got)
	}
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "could not check M-8: ") {
		t.Errorf("warnings = %v", warnings)
	}
}

func TestSyncDeleteBranches(t *testing.T) {
	t.Parallel()
	e := newMergedEnv(t)
	remoteBefore := gitCmd(t, e.origin, "for-each-ref")
	res, err := e.sync(t, SyncOptions{DeleteBranches: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.NewlyMerged) != 2 {
		t.Fatalf("result = %+v", res)
	}
	deleted, kept := res.NewlyMerged[0], res.NewlyMerged[1]
	if !deleted.BranchDeleted || deleted.DeleteError != "" || e.branchExists(t, mergeBranch) {
		t.Errorf("merged branch: %+v", deleted)
	}
	if kept.BranchDeleted || kept.DeleteError == "" || !e.branchExists(t, "ralph/squashed") {
		t.Errorf("squashed branch: %+v", kept)
	}
	if len(res.Warnings) != 1 || res.Warnings[0] != "kept branch ralph/squashed: "+kept.DeleteError {
		t.Errorf("warnings = %q", res.Warnings)
	}
	for _, b := range []string{"ralph/premerged", "ralph/unmerged", "ralph/open"} {
		if !e.branchExists(t, b) {
			t.Errorf("%s was deleted", b)
		}
	}
	if got := gitCmd(t, e.origin, "for-each-ref"); got != remoteBefore {
		t.Errorf("remote changed:\n%s\n%s", remoteBefore, got)
	}
}

func TestSyncDeleteBranchesCheckedOutElsewhere(t *testing.T) {
	t.Parallel()
	e := newMergedEnv(t)
	e.git(t, "worktree", "add", "--quiet", filepath.Join(t.TempDir(), "wt"), mergeBranch)
	res, err := e.sync(t, SyncOptions{DeleteBranches: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.NewlyMerged[0].BranchDeleted || res.NewlyMerged[0].DeleteError == "" || !e.branchExists(t, mergeBranch) {
		t.Errorf("result = %+v", res.NewlyMerged)
	}
}

func TestSyncDeleteBranchesOffByDefaultAndDryRun(t *testing.T) {
	t.Parallel()
	for _, opts := range []SyncOptions{{}, {DryRun: true, DeleteBranches: true}} {
		e := newMergedEnv(t)
		res, err := e.sync(t, opts)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range res.NewlyMerged {
			if m.BranchDeleted || m.DeleteError != "" {
				t.Errorf("%+v: %+v", opts, m)
			}
		}
		if len(res.Warnings) != 0 || !e.branchExists(t, mergeBranch) || !e.branchExists(t, "ralph/squashed") {
			t.Errorf("%+v: %+v", opts, res)
		}
	}
}

func TestSyncDeleteBranchesNothingWithoutSync(t *testing.T) {
	t.Parallel()
	t.Run("current", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		res, err := e.sync(t, SyncOptions{DeleteBranches: true})
		if err != nil || len(res.NewlyMerged) != 0 || !e.branchExists(t, mergeBranch) {
			t.Fatalf("%+v, %v", res, err)
		}
	})
	t.Run("refusal", func(t *testing.T) {
		t.Parallel()
		e := newMergedEnv(t)
		e.commitFile(t, "local.txt")
		_, err := e.sync(t, SyncOptions{DeleteBranches: true})
		if !errors.Is(err, errs.ErrNeedsHuman) || !e.branchExists(t, mergeBranch) {
			t.Fatalf("%v", err)
		}
	})
}

func TestSyncDeleteBranchesAlreadyGone(t *testing.T) {
	t.Parallel()
	e := newMergedEnv(t)
	e.git(t, "branch", "-D", mergeBranch)
	res, err := e.sync(t, SyncOptions{DeleteBranches: true})
	if err != nil || res.NewlyMerged[0].BranchDeleted || res.NewlyMerged[0].DeleteError != "" {
		t.Fatalf("%+v, %v", res, err)
	}
}

func TestSyncResultDeleteBranchesSkipsBase(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	r := SyncResult{BaseBranch: "main", Warnings: []string{}, NewlyMerged: []MergedMilestone{{ID: "M-9", Branch: "main", BranchExists: true}}}
	r.deleteBranches(t.Context(), git.Repo{Dir: e.dir})
	if r.NewlyMerged[0].BranchDeleted || r.NewlyMerged[0].DeleteError != "" || len(r.Warnings) != 1 || !e.branchExists(t, "main") {
		t.Fatalf("%+v", r)
	}
}

// newOneOff creates a one-off driven to DONE, on a branch one commit beyond
// main, and returns its task ID.
func (e *mergeEnv) newOneOff(t *testing.T, title, branch string) string {
	t.Helper()
	ctx := t.Context()
	svc := e.svc.WithImplicit()
	tv, err := svc.CreateOneOff(ctx, service.OneOffInput{Title: title, Description: "d", AcceptanceCriteria: "c"})
	if err != nil {
		t.Fatal(err)
	}
	tid := mustID(t, domain.KindTask, tv.ID)
	for _, s := range []domain.Status{domain.StatusInProgress, domain.StatusDone} {
		if _, err := svc.SetTaskStatus(ctx, tid, s, "r"); err != nil {
			t.Fatal(err)
		}
	}
	w, err := svc.ResolveWork(ctx, tv.ID)
	if err != nil {
		t.Fatal(err)
	}
	base := e.rev(t, "main")
	e.git(t, "switch", "--quiet", "-c", branch)
	e.commitFile(t, branch[strings.LastIndex(branch, "/")+1:]+".txt")
	head := e.rev(t, "HEAD")
	e.git(t, "switch", "--quiet", "main")
	if err := svc.RecordMilestoneGit(ctx, w.MilestoneID, domain.MilestoneGit{Branch: branch, BaseCommit: base, HeadCommit: head}); err != nil {
		t.Fatal(err)
	}
	return tv.ID
}

func TestNewlyMergedIncludesOneOff(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	task := e.newOneOff(t, "Fix login", "ralph/t-oneoff")
	e.mergeOnRemote(t, map[string]string{mergeBranch: "", "ralph/t-oneoff": ""})
	from := e.rev(t, "main")
	e.git(t, "fetch", "--quiet", "origin", "main")
	to := e.rev(t, "origin/main")
	got, warnings, err := NewlyMerged(t.Context(), e.svc, e.cfg, e.dir, from, to)
	if err != nil {
		t.Fatal(err)
	}
	want := []MergedMilestone{
		{ID: "M-1", Branch: mergeBranch, BranchExists: true, MergedBy: drift.MergedByAncestry},
		{ID: task, OneOff: true, Branch: "ralph/t-oneoff", BranchExists: true, MergedBy: drift.MergedByAncestry},
	}
	if len(warnings) != 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("merged = %+v, warnings = %q, want %+v", got, warnings, want)
	}
}

func TestNewlyMergedOneOffNotMerged(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.newOneOff(t, "Fix login", "ralph/t-oneoff")
	e.mergeOnRemote(t, map[string]string{mergeBranch: ""})
	from := e.rev(t, "main")
	e.git(t, "fetch", "--quiet", "origin", "main")
	to := e.rev(t, "origin/main")
	got, warnings, err := NewlyMerged(t.Context(), e.svc, e.cfg, e.dir, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 || len(got) != 1 || got[0].ID != "M-1" || got[0].OneOff {
		t.Errorf("merged = %+v, warnings = %q", got, warnings)
	}
}

func TestSyncDeleteBranchesOneOff(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	task := e.newOneOff(t, "Fix login", "ralph/t-oneoff")
	e.mergeOnRemote(t, map[string]string{"ralph/t-oneoff": ""})
	res, err := e.sync(t, SyncOptions{DeleteBranches: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.NewlyMerged) != 1 || res.NewlyMerged[0].ID != task || !res.NewlyMerged[0].OneOff {
		t.Fatalf("result = %+v", res)
	}
	if m := res.NewlyMerged[0]; !m.BranchDeleted || m.DeleteError != "" || e.branchExists(t, "ralph/t-oneoff") {
		t.Errorf("one-off branch: %+v", m)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("warnings = %q", res.Warnings)
	}
}

func TestNewlyMergedWarningUsesTaskID(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	from := e.rev(t, "main")
	e.git(t, "fetch", "--quiet", "origin", "main")
	to := e.rev(t, "origin/main")
	task := e.newOneOff(t, "Fix login", "ralph/t-broken")
	tip := e.rev(t, "ralph/t-broken")
	object := filepath.Join(e.dir, ".git", "objects", tip[:2], tip[2:])
	if err := os.Chmod(object, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(object, []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, warnings, err := NewlyMerged(t.Context(), e.svc, e.cfg, e.dir, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) == 0 || !strings.HasPrefix(warnings[len(warnings)-1], "could not check "+task+": ") {
		t.Errorf("warnings = %q, want one for %s", warnings, task)
	}
	for _, w := range warnings {
		if strings.Contains(w, "M-2") {
			t.Errorf("warning names the hidden milestone: %q", w)
		}
	}
}
