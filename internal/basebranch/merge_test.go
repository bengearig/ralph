package basebranch

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/gittest"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

const mergeBranch = "ralph/M-1-work"

type mergeEnv struct {
	dir    string
	origin string
	svc    *service.Service
	st     store.Store
	pid    int64
	cfg    *config.Config
	iID    int64
	mID    int64
	repoID int64
	// base and tip are main and the milestone branch as built.
	base string
	tip  string
}

func gitCmd(t testing.TB, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t testing.TB, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustID(t *testing.T, kind domain.Kind, s string) int64 {
	t.Helper()
	id, err := domain.ParseID(kind, s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// workTree is the part of the merge environment that holds no absolute path:
// main with one commit, the milestone branch one commit ahead, main checked out.
var workTree = gittest.NewTemplate(func(t testing.TB, dir string) {
	gitCmd(t, dir, "init", "--quiet", "--initial-branch=main")
	writeFile(t, dir, "README.md")
	gitCmd(t, dir, "add", "README.md")
	gitCmd(t, dir, "commit", "--quiet", "-m", "initial")
	gitCmd(t, dir, "switch", "--quiet", "-c", mergeBranch)
	writeFile(t, dir, "work.txt")
	gitCmd(t, dir, "add", "work.txt")
	gitCmd(t, dir, "commit", "--quiet", "-m", "T-1: work")
	gitCmd(t, dir, "switch", "--quiet", "main")
})

// newMergeEnv builds a work tree on main with a bare remote, the milestone
// branch one commit ahead of main, and milestone M-1 DONE with a recorded git
// state and a clean drift check. main is checked out.
func newMergeEnv(t *testing.T) *mergeEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := t.Context()
	e := &mergeEnv{dir: workTree.Restore(t), origin: filepath.Join(t.TempDir(), "origin.git")}
	gitCmd(t, filepath.Dir(e.origin), "init", "--quiet", "--bare", "--initial-branch=main", e.origin)
	gitCmd(t, e.dir, "remote", "add", "origin", e.origin)
	gitCmd(t, e.dir, "push", "--quiet", "origin", "main")
	heads := strings.Fields(gitCmd(t, e.dir, "rev-parse", "main", mergeBranch))
	if len(heads) != 2 {
		t.Fatalf("rev-parse main %s: %q", mergeBranch, heads)
	}
	e.base, e.tip = heads[0], heads[1]
	base, tip := e.base, e.tip

	st, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p, err := store.EnsureImplicitProject(ctx, st, "Demo")
	if err != nil {
		t.Fatal(err)
	}
	e.st, e.pid = st, p.Project.ID
	e.svc, err = service.New(st, service.Options{ProjectID: p.Project.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.repoID = p.Repository.ID
	loaded, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatal(err)
	}
	e.cfg = loaded.Config

	i, err := e.svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Single sign-on"})
	if err != nil {
		t.Fatal(err)
	}
	e.iID = mustID(t, domain.KindInitiative, i.ID)
	m, err := e.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: e.iID, Title: "OIDC login"})
	if err != nil {
		t.Fatal(err)
	}
	e.mID = mustID(t, domain.KindMilestone, m.ID)
	e.addTask(t, domain.StatusDone, tip)
	if err := e.svc.RecordMilestoneGit(ctx, e.mID, domain.MilestoneGit{Branch: mergeBranch, BaseCommit: base, HeadCommit: tip}); err != nil {
		t.Fatal(err)
	}
	return e
}

// addTask creates a task in the milestone and drives it to status; a DONE task
// records commit when it is not empty.
func (e *mergeEnv) addTask(t *testing.T, status domain.Status, commit string) {
	t.Helper()
	ctx := t.Context()
	tv, err := e.svc.CreateTask(ctx, service.TaskInput{MilestoneID: e.mID, Title: "Work", Description: "d", AcceptanceCriteria: "c"})
	if err != nil {
		t.Fatal(err)
	}
	id := mustID(t, domain.KindTask, tv.ID)
	steps := map[domain.Status][]domain.Status{
		domain.StatusTodo: {domain.StatusTodo},
		domain.StatusDone: {domain.StatusTodo, domain.StatusInProgress, domain.StatusDone},
	}[status]
	for _, s := range steps {
		if _, err := e.svc.SetTaskStatus(ctx, id, s, "r"); err != nil {
			t.Fatal(err)
		}
	}
	if commit != "" {
		if err := e.svc.RecordTaskCommit(ctx, id, commit); err != nil {
			t.Fatal(err)
		}
	}
}

func (e *mergeEnv) git(t *testing.T, args ...string) string {
	t.Helper()
	return gitCmd(t, e.dir, args...)
}

// commitFile commits a new file on the checked-out branch.
func (e *mergeEnv) commitFile(t *testing.T, name string) {
	t.Helper()
	writeFile(t, e.dir, name)
	e.git(t, "add", name)
	e.git(t, "commit", "--quiet", "-m", "add "+name)
}

func (e *mergeEnv) merge(t *testing.T, opts MergeOptions) (MergeResult, error) {
	t.Helper()
	return Merge(t.Context(), e.svc, e.cfg, e.dir, e.mID, opts)
}

type snapshot struct{ branch, head, base, tree string }

func (e *mergeEnv) snapshot(t *testing.T) snapshot {
	t.Helper()
	heads := strings.Fields(e.git(t, "rev-parse", "HEAD", "main"))
	if len(heads) != 2 {
		t.Fatalf("rev-parse HEAD main: %q", heads)
	}
	return snapshot{
		branch: e.git(t, "branch", "--show-current"),
		head:   heads[0],
		base:   heads[1],
		tree:   e.git(t, "status", "--porcelain"),
	}
}

func (e *mergeEnv) assertRefusal(t *testing.T, opts MergeOptions, needsHuman bool, contains ...string) {
	t.Helper()
	before := e.snapshot(t)
	res, err := e.merge(t, opts)
	if err == nil {
		t.Fatalf("merge succeeded: %+v", res)
	}
	if got := errors.Is(err, errs.ErrNeedsHuman); got != needsHuman {
		t.Errorf("err = %v, needs human = %v, want %v", err, got, needsHuman)
	}
	for _, c := range contains {
		if !strings.Contains(err.Error(), c) {
			t.Errorf("err = %q, want it to contain %q", err, c)
		}
	}
	if res.Merged || res.BranchDeleted {
		t.Errorf("result = %+v", res)
	}
	if after := e.snapshot(t); after != before {
		t.Errorf("state changed from %+v to %+v", before, after)
	}
}

func TestMergeFastForwards(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	oldBase, tip := e.base, e.tip
	res, err := e.merge(t, MergeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Merged || res.AlreadyMerged || res.DryRun || res.BranchDeleted || len(res.Warnings) != 0 || res.Warnings == nil {
		t.Errorf("result = %+v", res)
	}
	if res.Milestone != "M-1" || res.Branch != mergeBranch || res.BaseBranch != "main" || res.From != oldBase || res.To != tip {
		t.Errorf("result = %+v, want from %s to %s", res, oldBase, tip)
	}
	if b := e.git(t, "branch", "--show-current"); b != "main" {
		t.Errorf("on %q, want main", b)
	}
	if got := e.git(t, "rev-parse", "main"); got != tip {
		t.Errorf("main = %s, want %s", got, tip)
	}
	if e.git(t, "branch", "--list", mergeBranch) == "" {
		t.Error("branch should remain")
	}
	if merges := e.git(t, "rev-list", "--merges", "main"); merges != "" {
		t.Errorf("merge commits: %s", merges)
	}
}

func TestMergeDeleteBranch(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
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
}

func TestMergeDeleteRefusedWarns(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	// The safe delete refuses a branch checked out in another worktree.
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

func TestMergeDryRun(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	oldBase, tip := e.base, e.tip
	before := e.snapshot(t)
	res, err := e.merge(t, MergeOptions{DryRun: true, DeleteBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.DryRun || res.Merged || res.BranchDeleted || res.From != oldBase || res.To != tip || res.Branch != mergeBranch {
		t.Errorf("result = %+v", res)
	}
	if after := e.snapshot(t); after != before {
		t.Errorf("dry run changed %+v to %+v", before, after)
	}
	if e.git(t, "branch", "--list", mergeBranch) == "" {
		t.Error("branch should remain")
	}
}

func TestMergeRefusesUnfinishedMilestone(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.addTask(t, domain.StatusTodo, "")
	e.assertRefusal(t, MergeOptions{}, true, "M-1 is IN_PROGRESS, not DONE")
}

func TestMergeRefusesArchivedInitiative(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	if _, err := e.svc.ArchiveInitiative(t.Context(), e.iID, service.DocumentChoice{}); err != nil {
		t.Fatal(err)
	}
	e.assertRefusal(t, MergeOptions{}, false, "archived")
}

func TestMergeRefusesHeldLock(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	if err := os.MkdirAll(filepath.Join(e.dir, names.ProjectDir), 0o755); err != nil {
		t.Fatal(err)
	}
	path := config.LoopLockPath(e.dir, e.cfg)
	lock, err := looplock.Acquire(path, "milestone M-9")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	e.assertRefusal(t, MergeOptions{}, false, path, "M-9", "pid")
}

func TestMergeRefusesDrift(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.git(t, "switch", "--quiet", mergeBranch)
	e.commitFile(t, "extra.txt")
	e.git(t, "switch", "--quiet", "main")
	e.assertRefusal(t, MergeOptions{}, true, names.Binary+" milestone reconcile M-1")
}

func TestMergeRefusesDirtyTree(t *testing.T) {
	t.Parallel()
	t.Run("few", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		writeFile(t, e.dir, "scratch.txt")
		e.assertRefusal(t, MergeOptions{}, true, "scratch.txt")
	})
	t.Run("many", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		for i := range 8 {
			writeFile(t, e.dir, fmt.Sprintf("scratch%d.txt", i))
		}
		e.assertRefusal(t, MergeOptions{}, true, "scratch0.txt", "and 3 more")
	})
}

func TestMergeRefusesMissingBranches(t *testing.T) {
	t.Parallel()
	t.Run("base", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		trunk := "trunk"
		if _, err := e.svc.UpdateRepository(t.Context(), e.repoID, service.RepositoryPatch{BaseBranch: &trunk}); err != nil {
			t.Fatal(err)
		}
		e.assertRefusal(t, MergeOptions{}, false, "trunk")
	})
	t.Run("milestone branch", func(t *testing.T) {
		t.Parallel()
		e := newMergeEnv(t)
		e.git(t, "branch", "-m", mergeBranch, "renamed")
		e.assertRefusal(t, MergeOptions{}, true, mergeBranch)
	})
}

func TestMergeRefusesAdvancedBase(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.commitFile(t, "mainline.txt")
	e.assertRefusal(t, MergeOptions{}, true, "rebase")
}

func TestMergeFromAnotherBranch(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.git(t, "switch", "--quiet", "-c", "scratch")
	res, err := e.merge(t, MergeOptions{})
	if err != nil || !res.Merged {
		t.Fatalf("merge: %+v, %v", res, err)
	}
	if b := e.git(t, "branch", "--show-current"); b != "main" {
		t.Errorf("on %q, want main", b)
	}
}

func TestMergeFromDetachedHead(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.git(t, "switch", "--quiet", "--detach")
	res, err := e.merge(t, MergeOptions{})
	if err != nil || !res.Merged {
		t.Fatalf("merge: %+v, %v", res, err)
	}
	if b := e.git(t, "branch", "--show-current"); b != "main" {
		t.Errorf("on %q, want main", b)
	}
}

func TestMergeFailureRestoresStart(t *testing.T) {
	t.Parallel()
	// A lock on main's ref passes every check and fails the fast-forward.
	for _, start := range []string{"scratch", "detached"} {
		t.Run(start, func(t *testing.T) {
			t.Parallel()
			e := newMergeEnv(t)
			args := []string{"switch", "--quiet", "-c", "scratch"}
			if start == "detached" {
				args = []string{"switch", "--quiet", "--detach"}
			}
			e.git(t, args...)
			before := e.snapshot(t)
			lock := filepath.Join(e.dir, ".git", "refs", "heads", "main.lock")
			if err := os.WriteFile(lock, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			res, err := e.merge(t, MergeOptions{DeleteBranch: true})
			if err == nil {
				t.Fatalf("merge succeeded: %+v", res)
			}
			if res.Merged || res.BranchDeleted {
				t.Errorf("result = %+v", res)
			}
			if err := os.Remove(lock); err != nil {
				t.Fatal(err)
			}
			if after := e.snapshot(t); after != before {
				t.Errorf("state changed from %+v to %+v", before, after)
			}
		})
	}
}

func TestMergeAlreadyMerged(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.git(t, "merge", "--quiet", "--ff-only", mergeBranch)
	before := e.snapshot(t)
	res, err := e.merge(t, MergeOptions{DeleteBranch: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.AlreadyMerged || res.Merged || res.BranchDeleted || res.Milestone != "M-1" || res.BaseBranch != "main" {
		t.Errorf("result = %+v", res)
	}
	if after := e.snapshot(t); after != before {
		t.Errorf("state changed from %+v to %+v", before, after)
	}
	if e.git(t, "branch", "--list", mergeBranch) == "" {
		t.Error("an already merged milestone's branch should not be deleted")
	}
}
