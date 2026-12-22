package loop

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/executor"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/service"
)

const testInitiativeBranch = "ralph/initiative/single-sign-on"

// initiative creates the initiative branch at main's tip and records it.
func (b *branchEnv) initiative(t *testing.T) (tip string) {
	t.Helper()
	tip = b.rev(t, "main")
	gitCmd(t, b.dir, "branch", testInitiativeBranch, tip)
	g := domain.InitiativeGit{Branch: testInitiativeBranch, BaseCommit: tip}
	if err := b.svc.RecordInitiativeGit(t.Context(), b.iID, g); err != nil {
		t.Fatal(err)
	}
	return tip
}

func (b *branchEnv) initiativeRun() branchRun {
	r := b.run()
	r.plan.Initiative = Ref{ID: domain.FormatID(domain.KindInitiative, b.iID)}
	r.plan.BaseBranch = testInitiativeBranch
	r.plan.InitiativeBranch = testInitiativeBranch
	return r
}

func (b *branchEnv) prepareInitiative(t *testing.T) error {
	t.Helper()
	return prepareBranch(t.Context(), b.initiativeRun())
}

func (b *branchEnv) commitOn(t *testing.T, branch, file string) string {
	t.Helper()
	gitCmd(t, b.dir, "switch", "--quiet", branch)
	commitFile(t, b.dir, file)
	tip := b.rev(t, "HEAD")
	gitCmd(t, b.dir, "switch", "--quiet", "main")
	return tip
}

func (b *branchEnv) wantInitiativeBase(t *testing.T, base string) {
	t.Helper()
	i, err := b.st.GetInitiative(t.Context(), b.iID)
	if err != nil {
		t.Fatal(err)
	}
	if i.Git.BaseCommit != base {
		t.Errorf("initiative base = %s, want %s", i.Git.BaseCommit, base)
	}
}

func (b *branchEnv) refs(t *testing.T) string {
	t.Helper()
	return gitCmd(t, b.dir, "for-each-ref", "--format=%(refname) %(objectname)") + "\n" + currentBranch(t, b.dir)
}

func divergedMessage() string {
	return "main has commits that " + testInitiativeBranch + " lacks; run git switch " + testInitiativeBranch + " && git merge main, then rerun"
}

func TestCatchUpNothingWhenInitiativeBranchHasBase(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	base := b.initiative(t)
	tip := b.commitOn(t, testInitiativeBranch, "earlier.txt")
	if err := b.prepareInitiative(t); err != nil {
		t.Fatal(err)
	}
	b.wantRecord(t, testMilestoneBranch, tip, tip)
	b.wantInitiativeBase(t, base)
	if strings.Contains(b.out.String(), "fast-forwarded") {
		t.Errorf("feed:\n%s", b.out.String())
	}
}

func TestCatchUpFastForwards(t *testing.T) {
	t.Parallel()
	for _, checkedOut := range []bool{false, true} {
		b := newBranchEnv(t)
		b.initiative(t)
		commitFile(t, b.dir, "main-moves-on.txt")
		main := b.rev(t, "main")
		if checkedOut {
			gitCmd(t, b.dir, "switch", "--quiet", testInitiativeBranch)
		}
		if err := b.prepareInitiative(t); err != nil {
			t.Fatalf("checkedOut=%t: %v", checkedOut, err)
		}
		if got := b.rev(t, testInitiativeBranch); got != main {
			t.Errorf("checkedOut=%t: initiative branch = %s, want %s", checkedOut, got, main)
		}
		b.wantRecord(t, testMilestoneBranch, main, main)
		b.wantInitiativeBase(t, main)
		if st := gitCmd(t, b.dir, "status", "--porcelain"); st != "" {
			t.Errorf("checkedOut=%t: status = %q", checkedOut, st)
		}
		want := "! fast-forwarded " + testInitiativeBranch + " to main"
		if !strings.Contains(b.out.String(), want) {
			t.Errorf("feed:\n%s", b.out.String())
		}
	}
}

func TestCatchUpKeepsBaseOfBranchWithWork(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	base := b.initiative(t)
	b.commitOn(t, testInitiativeBranch, "earlier.txt")
	gitCmd(t, b.dir, "merge", "--quiet", "--ff-only", testInitiativeBranch)
	commitFile(t, b.dir, "main-moves-on.txt")
	if err := b.prepareInitiative(t); err != nil {
		t.Fatal(err)
	}
	if got, want := b.rev(t, testInitiativeBranch), b.rev(t, "main"); got != want {
		t.Errorf("initiative branch = %s, want %s", got, want)
	}
	b.wantInitiativeBase(t, base)
}

func TestCatchUpRefusals(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, b *branchEnv)
		want    string
	}{
		"diverged": {func(t *testing.T, b *branchEnv) {
			b.commitOn(t, testInitiativeBranch, "earlier.txt")
			commitFile(t, b.dir, "main-moves-on.txt")
		}, divergedMessage()},
		"another work tree": {func(t *testing.T, b *branchEnv) {
			commitFile(t, b.dir, "main-moves-on.txt")
			gitCmd(t, b.dir, "worktree", "add", "--quiet", filepath.Join(t.TempDir(), "wt"), testInitiativeBranch)
		}, "checked out in another work tree"},
		"missing": {func(t *testing.T, b *branchEnv) {
			gitCmd(t, b.dir, "branch", "--quiet", "-D", testInitiativeBranch)
		}, "initiative drop-branch I-1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBranchEnv(t)
			b.initiative(t)
			tc.prepare(t, b)
			before := b.refs(t)
			err := b.prepareInitiative(t)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if !strings.Contains(b.out.String(), "■ ") {
				t.Errorf("feed:\n%s", b.out.String())
			}
			if after := b.refs(t); after != before {
				t.Errorf("refs changed:\n%s\nwas\n%s", after, before)
			}
			b.wantRecord(t, "", "", "")
		})
	}
}

func TestCatchUpMovesNothingInDirtyTree(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	b.initiative(t)
	commitFile(t, b.dir, "main-moves-on.txt")
	b.write(t, "wip.txt", "wip\n")
	before := b.refs(t)
	err := b.prepareInitiative(t)
	if err == nil || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Fatalf("err = %v", err)
	}
	if after := b.refs(t); after != before {
		t.Errorf("refs changed:\n%s\nwas\n%s", after, before)
	}
}

func TestCatchUpDoesNotHoldUpStartedMilestone(t *testing.T) {
	t.Parallel()
	for _, missing := range []bool{false, true} {
		b := newBranchEnv(t)
		b.initiative(t)
		base, head := b.startedBranch(t)
		b.commitOn(t, testInitiativeBranch, "earlier.txt")
		commitFile(t, b.dir, "main-moves-on.txt")
		initiative := b.rev(t, testInitiativeBranch)
		if missing {
			// The remote-tracking ref still serves the drift check.
			gitCmd(t, b.dir, "update-ref", "refs/remotes/origin/"+testInitiativeBranch, initiative)
			gitCmd(t, b.dir, "branch", "--quiet", "-D", testInitiativeBranch)
		}
		if err := b.prepareInitiative(t); err != nil {
			t.Fatalf("missing=%t: %v", missing, err)
		}
		b.wantRecord(t, testMilestoneBranch, base, head)
		if !missing && b.rev(t, testInitiativeBranch) != initiative {
			t.Error("initiative branch moved")
		}
	}
}

func TestCatchUpFastForwardsUnstartedMilestone(t *testing.T) {
	t.Parallel()
	for name, moved := range map[string]bool{"stale": false, "moved onto the repository base": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBranchEnv(t)
			base := b.initiative(t)
			gitCmd(t, b.dir, "branch", testMilestoneBranch, base)
			b.record(t, testMilestoneBranch, base, base)
			commitFile(t, b.dir, "main-moves-on.txt")
			main := b.rev(t, "main")
			if moved {
				gitCmd(t, b.dir, "branch", "--force", testMilestoneBranch, main)
			}
			if err := b.prepareInitiative(t); err != nil {
				t.Fatal(err)
			}
			for _, ref := range []string{testInitiativeBranch, testMilestoneBranch} {
				if got := b.rev(t, ref); got != main {
					t.Errorf("%s = %s, want %s", ref, got, main)
				}
			}
			b.wantRecord(t, testMilestoneBranch, main, main)
		})
	}
}

func TestPlanUsesInitiativeBranch(t *testing.T) {
	t.Parallel()
	b := newBranchEnv(t)
	b.initiative(t)
	b.task(t, "a", 1, domain.StatusTodo)
	plan, err := b.planner().Plan(t.Context(), b.mID)
	if err != nil {
		t.Fatal(err)
	}
	if plan.BaseBranch != testInitiativeBranch || plan.InitiativeBranch != testInitiativeBranch {
		t.Errorf("base %q, initiative branch %q", plan.BaseBranch, plan.InitiativeBranch)
	}
}

func TestPlanDryRunReportsCatchUp(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, b *branchEnv)
		want    string
	}{
		"nothing": {func(*testing.T, *branchEnv) {}, ""},
		"fast-forward": {func(t *testing.T, b *branchEnv) {
			commitFile(t, b.dir, "main-moves-on.txt")
		}, "would fast-forward " + testInitiativeBranch + " to main"},
		"diverged": {func(t *testing.T, b *branchEnv) {
			b.commitOn(t, testInitiativeBranch, "earlier.txt")
			commitFile(t, b.dir, "main-moves-on.txt")
		}, "would refuse: " + divergedMessage()},
		"dirty initiative branch": {func(t *testing.T, b *branchEnv) {
			commitFile(t, b.dir, "main-moves-on.txt")
			gitCmd(t, b.dir, "switch", "--quiet", testInitiativeBranch)
			b.write(t, "wip.txt", "wip\n")
		}, "would refuse: could not fast-forward"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBranchEnv(t)
			base := b.initiative(t)
			b.task(t, "a", 1, domain.StatusTodo)
			tc.prepare(t, b)
			before := b.refs(t)
			p := b.planner()
			p.WarnOnly, p.Force = true, true
			plan, err := p.Plan(t.Context(), b.mID)
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Join(plan.Warnings, "\n")
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Errorf("warnings = %q, want %q", got, tc.want)
			}
			if after := b.refs(t); after != before {
				t.Errorf("refs changed:\n%s\nwas\n%s", after, before)
			}
			b.wantInitiativeBase(t, base)
			b.wantRecord(t, "", "", "")
		})
	}
}

func TestRunBuildsOnInitiativeBranch(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	e.initiative(t)
	e.task(t, "first", 1, domain.StatusTodo)
	if _, err := e.run(t, t.Context(), doneSession(e, t)); err != nil {
		t.Fatal(err)
	}
	if want := "■ M-1 is DONE; next: ralph milestone merge M-1\n"; !strings.Contains(e.out.String(), want) {
		t.Errorf("feed:\n%s", e.out.String())
	}
	gitCmd(t, e.dir, "branch", "--force", testInitiativeBranch, testMilestoneBranch)
	merged := e.rev(t, testInitiativeBranch)

	m, err := e.svc.CreateMilestone(t.Context(), service.MilestoneInput{InitiativeID: e.iID, Title: "Second"})
	if err != nil {
		t.Fatal(err)
	}
	if e.mID, err = domain.ParseID(domain.KindMilestone, m.ID); err != nil {
		t.Fatal(err)
	}
	e.task(t, "second", 1, domain.StatusTodo)
	out, err := e.run(t, t.Context(), func(_ context.Context, _ int, _ executor.Session) (harness.Result, error) {
		e.writeFile(t, "second.txt")
		e.setCurrent(t, domain.StatusDone, "finished")
		return okResult, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, base, _ := e.milestone(t); base != merged {
		t.Errorf("second milestone's base = %s, want %s", base, merged)
	}
	gitCmd(t, e.dir, "merge-base", "--is-ancestor", merged, out.Branch)
	e.wantOnStart(t)
}
