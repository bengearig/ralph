package loop

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
)

type branchEnv struct {
	*env
	repo git.Repo
	out  bytes.Buffer
}

// newBranchEnv creates a repository on main with one commit, in the
// directory of a milestone M-1.
func newBranchEnv(t *testing.T) *branchEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	e := newEnv(t)
	e.dir = readmeRepo.Restore(t)
	return &branchEnv{env: e, repo: git.Repo{Dir: e.dir, Exclude: ".ralph"}}
}

func (b *branchEnv) run() branchRun {
	return branchRun{
		plan: Plan{
			Milestone:   Ref{ID: domain.FormatID(domain.KindMilestone, b.mID)},
			MilestoneID: b.mID,
			Branch:      testMilestoneBranch,
			BaseBranch:  "main",
		},
		repo: b.repo,
		svc:  b.svc,
		cfg:  b.cfg,
		feed: feed{w: &b.out},
	}
}

func (b *branchEnv) prepare(t *testing.T) error {
	t.Helper()
	return prepareBranch(t.Context(), b.run())
}

func (b *branchEnv) rev(t *testing.T, ref string) string {
	t.Helper()
	return gitCmd(t, b.dir, "rev-parse", ref)
}

func (b *branchEnv) record(t *testing.T, branch, base, head string) {
	t.Helper()
	g := domain.MilestoneGit{Branch: branch, BaseCommit: base, HeadCommit: head}
	if err := b.svc.RecordMilestoneGit(t.Context(), b.mID, g); err != nil {
		t.Fatal(err)
	}
}

func (b *branchEnv) milestone(t *testing.T) (branch, base, head string) {
	t.Helper()
	m, err := b.svc.GetMilestone(t.Context(), b.mID)
	if err != nil {
		t.Fatal(err)
	}
	return m.Branch, m.BaseCommit, m.HeadCommit
}

func (b *branchEnv) wantRecord(t *testing.T, branch, base, head string) {
	t.Helper()
	if gb, gbase, ghead := b.milestone(t); gb != branch || gbase != base || ghead != head {
		t.Errorf("record = %q base %q head %q; want %q base %q head %q", gb, gbase, ghead, branch, base, head)
	}
}

func (b *branchEnv) markDone(t *testing.T) {
	t.Helper()
	id := b.task(t, "finished", 0, domain.StatusInProgress)
	if _, err := b.svc.SetTaskStatus(t.Context(), id, domain.StatusDone, "because"); err != nil {
		t.Fatal(err)
	}
}

func (b *branchEnv) wantNeedsHuman(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want ErrNeedsHuman", err)
	}
	if !strings.Contains(err.Error(), "milestone reconcile M-1") {
		t.Errorf("err = %q, want the reconcile command", err)
	}
}

// startedBranch records a milestone branch with one commit of its own and a
// DONE task, and leaves main checked out. It returns the base and head.
func (b *branchEnv) startedBranch(t *testing.T) (base, head string) {
	t.Helper()
	base = b.rev(t, "main")
	gitCmd(t, b.dir, "switch", "--quiet", "-c", testMilestoneBranch)
	commitFile(t, b.dir, "work.txt")
	head = b.rev(t, "HEAD")
	gitCmd(t, b.dir, "switch", "--quiet", "main")
	b.markDone(t)
	b.record(t, testMilestoneBranch, base, head)
	return base, head
}

func TestPrepareCreatesAndRecordsBranch(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	tip := b.rev(t, "main")
	if err := b.prepare(t); err != nil {
		t.Fatal(err)
	}
	if cur := currentBranch(t, b.dir); cur != testMilestoneBranch {
		t.Errorf("branch = %q", cur)
	}
	b.wantRecord(t, testMilestoneBranch, tip, tip)
	if up := gitCmd(t, b.dir, "for-each-ref", "--format=%(upstream)", "refs/heads/"+testMilestoneBranch); up != "" {
		t.Errorf("branch has tracking configuration: %q", up)
	}
	if !strings.Contains(b.out.String(), "creating "+testMilestoneBranch+" from main") {
		t.Errorf("feed:\n%s", b.out.String())
	}
}

func TestPrepareAdoptsExistingUnrecordedBranch(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	gitCmd(t, b.dir, "switch", "--quiet", "-c", testMilestoneBranch)
	commitFile(t, b.dir, "earlier.txt")
	gitCmd(t, b.dir, "switch", "--quiet", "main")
	commitFile(t, b.dir, "main-moves-on.txt")
	tip := b.rev(t, testMilestoneBranch)
	base := gitCmd(t, b.dir, "merge-base", testMilestoneBranch, "main")
	if err := b.prepare(t); err != nil {
		t.Fatal(err)
	}
	if cur := currentBranch(t, b.dir); cur != testMilestoneBranch {
		t.Errorf("branch = %q", cur)
	}
	b.wantRecord(t, testMilestoneBranch, base, tip)
	if !strings.Contains(b.out.String(), "switching to "+testMilestoneBranch) {
		t.Errorf("feed:\n%s", b.out.String())
	}
}

func TestPrepareAdoptsUnrelatedBranchWithoutBase(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	gitCmd(t, b.dir, "switch", "--quiet", "--orphan", testMilestoneBranch)
	commitFile(t, b.dir, "unrelated.txt")
	tip := b.rev(t, "HEAD")
	if err := b.prepare(t); err != nil {
		t.Fatal(err)
	}
	b.wantRecord(t, testMilestoneBranch, "", tip)
	if want := "! " + testMilestoneBranch + " shares no history with main; recording it without a base commit"; !strings.Contains(b.out.String(), want) {
		t.Errorf("feed:\n%s", b.out.String())
	}
}

func TestPrepareUsesRecordedBranch(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	gitCmd(t, b.dir, "branch", "feature/custom")
	b.record(t, "feature/custom", "", "")
	run := b.run()
	run.plan.Branch = "feature/custom"
	if err := prepareBranch(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if cur := currentBranch(t, b.dir); cur != "feature/custom" {
		t.Errorf("branch = %q", cur)
	}
	b.wantRecord(t, "feature/custom", "", "")
}

func TestPrepareRecordedBranchMustMatchPlan(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	gitCmd(t, b.dir, "branch", "feature/custom")
	b.record(t, "feature/custom", "", "")
	err := b.prepare(t)
	if err == nil || !strings.Contains(err.Error(), "feature/custom") || !strings.Contains(err.Error(), testMilestoneBranch) {
		t.Fatalf("err = %v", err)
	}
	if cur := currentBranch(t, b.dir); cur != "main" {
		t.Errorf("branch = %q, want main", cur)
	}
}

func TestPrepareRefusesDirtyTree(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	if err := os.WriteFile(filepath.Join(b.dir, "scratch.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := b.prepare(t)
	if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "scratch.txt") {
		t.Fatalf("err = %v", err)
	}
	if gb, _, _ := b.milestone(t); gb != "" {
		t.Errorf("recorded branch %q", gb)
	}
	if cur := currentBranch(t, b.dir); cur != "main" {
		t.Errorf("branch = %q, want main", cur)
	}
	if exists, _ := b.repo.BranchExists(t.Context(), testMilestoneBranch); exists {
		t.Error("branch was created")
	}
	if data, err := os.ReadFile(filepath.Join(b.dir, "scratch.txt")); err != nil || string(data) != "x" {
		t.Errorf("scratch.txt = %q, %v", data, err)
	}
}

func TestPrepareDirtyTreeOnMilestoneBranchProceeds(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	gitCmd(t, b.dir, "switch", "--quiet", "-c", testMilestoneBranch)
	tip := b.rev(t, "HEAD")
	if err := os.WriteFile(filepath.Join(b.dir, "scratch.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.prepare(t); err != nil {
		t.Fatal(err)
	}
	b.wantRecord(t, testMilestoneBranch, tip, tip)
	if _, err := os.Stat(filepath.Join(b.dir, "scratch.txt")); err != nil {
		t.Errorf("scratch.txt: %v", err)
	}
}

func TestPrepareRefusesDivergedBranch(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	base, head := b.startedBranch(t)
	gitCmd(t, b.dir, "switch", "--quiet", testMilestoneBranch)
	gitCmd(t, b.dir, "reset", "--quiet", "--hard", base)
	commitFile(t, b.dir, "other.txt")
	gitCmd(t, b.dir, "switch", "--quiet", "main")
	b.wantNeedsHuman(t, b.prepare(t))
	b.wantRecord(t, testMilestoneBranch, base, head)
	if cur := currentBranch(t, b.dir); cur != "main" {
		t.Errorf("branch = %q, want main", cur)
	}
}

func TestPrepareRefusesBranchBehind(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	base, head := b.startedBranch(t)
	gitCmd(t, b.dir, "branch", "--quiet", "--force", testMilestoneBranch, base)
	b.wantNeedsHuman(t, b.prepare(t))
	b.wantRecord(t, testMilestoneBranch, base, head)
}

func TestPrepareRefusesMergedBranch(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	base, head := b.startedBranch(t)
	gitCmd(t, b.dir, "merge", "--quiet", "--ff-only", testMilestoneBranch)
	err := b.prepare(t)
	b.wantNeedsHuman(t, err)
	if !strings.Contains(err.Error(), "already merged") {
		t.Errorf("err = %q", err)
	}
	b.wantRecord(t, testMilestoneBranch, base, head)
}

func TestPrepareRefusesMissingRecordedBranch(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	base, head := b.startedBranch(t)
	gitCmd(t, b.dir, "branch", "--quiet", "-D", testMilestoneBranch)
	err := b.prepare(t)
	b.wantNeedsHuman(t, err)
	if !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("err = %q", err)
	}
	b.wantRecord(t, testMilestoneBranch, base, head)
}

func TestPrepareAdoptsCommitsAhead(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	base, head := b.startedBranch(t)
	gitCmd(t, b.dir, "switch", "--quiet", testMilestoneBranch)
	commitFile(t, b.dir, "manual.txt")
	tip := b.rev(t, "HEAD")
	gitCmd(t, b.dir, "switch", "--quiet", "main")
	if err := b.prepare(t); err != nil {
		t.Fatal(err)
	}
	b.wantRecord(t, testMilestoneBranch, base, tip)
	if tip == head || !strings.Contains(b.out.String(), "1 commit(s) beyond the recorded head") {
		t.Errorf("feed:\n%s", b.out.String())
	}
}

func TestPrepareRerecordsUnstartedBranchMovedToBase(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	base := b.rev(t, "main")
	gitCmd(t, b.dir, "branch", testMilestoneBranch)
	b.record(t, testMilestoneBranch, base, base)
	commitFile(t, b.dir, "main-moves-on.txt")
	moved := b.rev(t, "main")
	gitCmd(t, b.dir, "branch", "--quiet", "--force", testMilestoneBranch, moved)
	if err := b.prepare(t); err != nil {
		t.Fatal(err)
	}
	b.wantRecord(t, testMilestoneBranch, moved, moved)
	if !strings.Contains(b.out.String(), "recording it as the base") {
		t.Errorf("feed:\n%s", b.out.String())
	}
}

// staleUnstarted records an unstarted branch at main's tip and then moves main
// on; it returns the old and the new tip.
func (b *branchEnv) staleUnstarted(t *testing.T) (base, tip string) {
	t.Helper()
	base = b.rev(t, "main")
	gitCmd(t, b.dir, "branch", testMilestoneBranch)
	b.record(t, testMilestoneBranch, base, base)
	commitFile(t, b.dir, "main-moves-on.txt")
	return base, b.rev(t, "main")
}

func TestPrepareFastForwardsStaleUnstartedBranch(t *testing.T) {
	t.Parallel()
	for _, onBranch := range []bool{false, true} {
		b := newBranchEnv(t)
		_, tip := b.staleUnstarted(t)
		if onBranch {
			gitCmd(t, b.dir, "switch", "--quiet", testMilestoneBranch)
		}
		if err := b.prepare(t); err != nil {
			t.Fatalf("onBranch=%v: %v", onBranch, err)
		}
		if got := b.rev(t, "HEAD"); got != tip {
			t.Errorf("onBranch=%v: HEAD = %s, want %s", onBranch, got, tip)
		}
		if cur := currentBranch(t, b.dir); cur != testMilestoneBranch {
			t.Errorf("onBranch=%v: branch = %q", onBranch, cur)
		}
		b.wantRecord(t, testMilestoneBranch, tip, tip)
		if !strings.Contains(b.out.String(), "fast-forwarded to") {
			t.Errorf("onBranch=%v: feed:\n%s", onBranch, b.out.String())
		}
	}
}

func TestPrepareDoesNotFastForwardInDirtyTree(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	base, _ := b.staleUnstarted(t)
	gitCmd(t, b.dir, "switch", "--quiet", testMilestoneBranch)
	if err := os.WriteFile(filepath.Join(b.dir, "scratch.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.prepare(t); err != nil {
		t.Fatal(err)
	}
	if got := b.rev(t, "HEAD"); got != base {
		t.Errorf("HEAD = %s, want unmoved %s", got, base)
	}
	if !strings.Contains(b.out.String(), "uncommitted changes; not fast-forwarding") {
		t.Errorf("feed:\n%s", b.out.String())
	}
	b.wantRecord(t, testMilestoneBranch, base, base)
}

func TestPrepareDoesNotFastForwardBranchWithOwnCommit(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	base, _ := b.staleUnstarted(t)
	gitCmd(t, b.dir, "switch", "--quiet", testMilestoneBranch)
	commitFile(t, b.dir, "manual.txt")
	own := b.rev(t, "HEAD")
	if err := b.prepare(t); err != nil {
		t.Fatal(err)
	}
	if got := b.rev(t, "HEAD"); got != own {
		t.Errorf("HEAD = %s, want unmoved %s", got, own)
	}
	if strings.Contains(b.out.String(), "fast-forward") {
		t.Errorf("feed:\n%s", b.out.String())
	}
	b.wantRecord(t, testMilestoneBranch, base, own)
}

func TestPrepareDoesNotFastForwardStartedMilestone(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	base, head := b.startedBranch(t)
	commitFile(t, b.dir, "main-moves-on.txt")
	if err := b.prepare(t); err != nil {
		t.Fatal(err)
	}
	if got := b.rev(t, "HEAD"); got != head {
		t.Errorf("HEAD = %s, want unmoved %s", got, head)
	}
	if strings.Contains(b.out.String(), "fast-forward") {
		t.Errorf("feed:\n%s", b.out.String())
	}
	b.wantRecord(t, testMilestoneBranch, base, head)
}

func TestPrepareDoesNotFastForwardBranchAtBaseTip(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	tip := b.rev(t, "main")
	gitCmd(t, b.dir, "branch", testMilestoneBranch)
	b.record(t, testMilestoneBranch, tip, tip)
	if err := b.prepare(t); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.out.String(), "fast-forward") || strings.Contains(b.out.String(), "!") {
		t.Errorf("feed:\n%s", b.out.String())
	}
	b.wantRecord(t, testMilestoneBranch, tip, tip)
}

func TestRecordHead(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	if err := b.prepare(t); err != nil {
		t.Fatal(err)
	}
	commitFile(t, b.dir, "work.txt")
	tip := b.rev(t, "HEAD")
	if err := recordHead(t.Context(), b.run(), &unreported{}); err != nil {
		t.Fatal(err)
	}
	if _, _, head := b.milestone(t); head != tip {
		t.Errorf("head = %q, want %q", head, tip)
	}
	if strings.Contains(b.out.String(), "could not record head") {
		t.Errorf("feed:\n%s", b.out.String())
	}
}

func TestRecordHeadFailureIsReported(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	if err := recordHead(t.Context(), b.run(), &unreported{}); err == nil {
		t.Error("no error")
	}
	if !strings.Contains(b.out.String(), "■ could not record head: ") {
		t.Errorf("feed:\n%s", b.out.String())
	}
}
