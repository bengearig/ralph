package cli

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/service"
)

// startedElsewhere is clone a having finished T-1 of M-1, with T-2 blocked, and
// a second clone b. Neither clone's loop pushes.
func startedElsewhere(t *testing.T) (a, b *loopClone, branch string) {
	t.Helper()
	a = newLoopClone(t, 2)
	a.rt.Environ = append(a.rt.Environ, "RALPH_REMOTE__PUSH_AFTER_TASK=false")
	a.fake.behave = func(_ context.Context, taskID string) (harness.Result, error) {
		if taskID == "T-2" {
			a.ok("task", "status", taskID, "BLOCKED", "--reason", "later")
			return harness.Result{Completed: true, Subtype: "success"}, nil
		}
		return a.finish(taskID)
	}
	if _, err := a.command("loop", "--milestone", "M-1"); !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("first run: %v", err)
	}
	b = a.secondClone()
	b.rt.Environ = append(b.rt.Environ, "RALPH_REMOTE__PUSH_AFTER_TASK=false")
	return a, b, a.record().Branch
}

func (c *loopClone) record() service.MilestoneView {
	c.t.Helper()
	m, err := c.client().GetMilestone(c.t.Context(), 1)
	if err != nil {
		c.t.Fatal(err)
	}
	return m
}

func (c *loopClone) push(ref string) {
	c.t.Helper()
	gitIn(c.t, c.dir, "push", "-q", c.bare, ref)
}

func (c *loopClone) tip(ref string) string {
	c.t.Helper()
	return gitIn(c.t, c.dir, "rev-parse", ref)
}

func (c *loopClone) wantNoBranch(branch string) {
	c.t.Helper()
	if out := gitIn(c.t, c.dir, "branch", "--list", branch); out != "" {
		c.t.Errorf("branch %s was created", branch)
	}
}

// commitOn commits file on branch and returns to main.
func (c *loopClone) commitOn(branch, file string) {
	c.t.Helper()
	gitIn(c.t, c.dir, "switch", "-q", branch)
	c.write(file, file+"\n")
	gitIn(c.t, c.dir, "add", "--", file)
	gitIn(c.t, c.dir, "commit", "-q", "-m", file)
	gitIn(c.t, c.dir, "switch", "-q", "main")
}

// refusesBranch requires every command that works M-1 to stop for a person,
// saying each of parts, and to leave the local branch where it is.
func (c *loopClone) refusesBranch(branch string, parts ...string) {
	c.t.Helper()
	before := gitIn(c.t, c.dir, "for-each-ref", "refs/heads")
	for _, args := range [][]string{
		{"loop", "--milestone", "M-1"},
		{"milestone", "reconcile", "M-1"},
		{"pr", "create", "--milestone", "M-1"},
	} {
		_, err := c.command(args...)
		if !errors.Is(err, errs.ErrNeedsHuman) {
			c.t.Errorf("%v: %v, want one needing a person", args, err)
			continue
		}
		wantOutput(c.t, err.Error(), parts...)
	}
	if after := gitIn(c.t, c.dir, "for-each-ref", "refs/heads"); after != before {
		c.t.Errorf("branches moved while %s was refused:\n%s\nwas:\n%s", branch, after, before)
	}
}

func (c *loopClone) prProvider() *fakePRProvider {
	c.t.Helper()
	f := &fakePRProvider{created: pr.PullRequest{Namespace: "acme", Repository: "widgets", Number: 7, URL: "provider-url"}}
	loaded, err := config.Load(config.Sources{ProjectFile: config.ProjectPath(c.dir), Environ: c.rt.Environ})
	if err != nil {
		c.t.Fatal(err)
	}
	prFakes.Store(loaded.Config.Project.Name, f)
	c.t.Cleanup(func() { prFakes.Delete(loaded.Config.Project.Name) })
	return f
}

func TestConnectedCloneContinuesAMilestoneStartedElsewhere(t *testing.T) {
	t.Parallel()
	a, b, branch := startedElsewhere(t)
	a.push(branch)
	b.ok("task", "status", "T-2", "TODO")

	b.ok("loop", "--milestone", "M-1")

	wantOutput(t, b.errOut, "created branch "+branch+" from origin/"+branch)
	for _, f := range []string{"T-1.txt", "T-2.txt"} {
		gitIn(t, b.dir, "cat-file", "-e", branch+":"+f)
	}
	head := b.tip(branch)
	if got := b.record().HeadCommit; got != head {
		t.Errorf("recorded head %s, want %s", got, head)
	}

	// Not pushed yet, so the first clone cannot act on it.
	stale := a.tip(branch)
	for _, args := range [][]string{
		{"milestone", "merge", "M-1"},
		{"milestone", "merge", "M-1", "--dry-run"},
		{"milestone", "reconcile", "M-1"},
		{"pr", "create", "--milestone", "M-1"},
	} {
		_, err := a.command(args...)
		if !errors.Is(err, errs.ErrNeedsHuman) {
			t.Errorf("%v: %v", args, err)
			continue
		}
		wantOutput(t, err.Error(), "was found neither here nor on origin", "remote.push_after_task", "reconcile M-1 --accept")
	}
	if a.tip(branch) != stale {
		t.Error("the stale branch moved")
	}
	b.push(branch)

	wantOutput(t, a.ok("milestone", "merge", "M-1", "--dry-run"), "would merge M-1", shortHash(head))
	if a.tip(branch) != stale {
		t.Error("the dry run moved the branch")
	}
	a.prProvider()
	wantOutput(t, a.ok("pr", "create", "--milestone", "M-1", "--dry-run"), "drift:    unchanged")
	if a.tip(branch) != stale {
		t.Error("the pr dry run moved the branch")
	}
	wantOutput(t, a.ok("pr", "create", "--milestone", "M-1"), "opened ")
	if a.tip(branch) != head {
		t.Errorf("the branch is at %s, want %s", a.tip(branch), head)
	}
	b.prProvider()
	wantOutput(t, b.ok("pr", "create", "--milestone", "M-1"), "exists ")
	wantOutput(t, b.ok("pr", "unlink", "--milestone", "M-1"), "unlinked ")
	wantOutput(t, a.ok("pr", "unlink", "--milestone", "M-1"), "nothing to unlink")

	wantOutput(t, a.ok("milestone", "merge", "M-1"), "merged M-1 into main", "recorded as merged")
	merged := a.record().MergedAt
	if merged == "" {
		t.Fatal("the merge was not recorded")
	}
	a.push("main")
	if out := b.ok("sync"); !strings.Contains(out, "fast-forwarded main") || strings.Contains(out, "recorded merged") {
		t.Errorf("sync = %q", out)
	}
	if out := b.ok("milestone", "merge", "M-1"); !strings.Contains(out, "already merged") || strings.Contains(out, "recorded") {
		t.Errorf("second merge = %q", out)
	}
	if got := b.record().MergedAt; got != merged {
		t.Errorf("merged_at changed from %s to %s", merged, got)
	}
}

func TestConnectedSyncRecordsAMergeOnce(t *testing.T) {
	t.Parallel()
	a, b, branch := startedElsewhere(t)
	a.ok("task", "status", "T-2", "CANCELLED")
	// Merged and deleted on the hosting service: b never has the branch.
	a.push(branch + ":main")

	wantOutput(t, b.ok("sync"), "recorded merged: M-1")
	if out := a.ok("sync"); strings.Contains(out, "recorded merged") {
		t.Errorf("second sync = %q", out)
	}
	wantOutput(t, b.ok("milestone", "merge", "M-1"), "already merged")
}

func TestConnectedCloneRefusesADivergedBranch(t *testing.T) {
	t.Parallel()
	a, b, branch := startedElsewhere(t)
	a.push(branch)
	b.ok("task", "status", "T-2", "TODO")
	wantOutput(t, b.ok("milestone", "reconcile", "M-1"), "state:    unchanged")
	b.commitOn(branch, "from-b.txt")
	a.commitOn(branch, "from-a.txt")
	a.push(branch)

	b.refusesBranch(branch, branch+" and origin/"+branch+" have diverged (1 ahead, 1 behind)", "remote.push_after_task", "reconcile M-1 --accept")

	// The report comes with the refusal, and a person may resolve it.
	out, err := b.command("milestone", "reconcile", "M-1")
	wantOutput(t, out, "state:    ahead")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Errorf("reconcile: %v", err)
	}
	tip := b.tip(branch)
	wantOutput(t, b.ok("milestone", "reconcile", "M-1", "--accept"), "accepted "+branch)
	wantOutput(t, b.errOut, "have diverged")
	if got := b.record().HeadCommit; got != tip || b.tip(branch) != tip {
		t.Errorf("head %s, tip %s, want %s", got, b.tip(branch), tip)
	}
}

func TestConnectedCloneRefusesAMissingHead(t *testing.T) {
	t.Parallel()
	a, b, branch := startedElsewhere(t)
	b.ok("task", "status", "T-2", "TODO")

	b.refusesBranch(branch, "was found neither here nor on origin", "remote.push_after_task")
	b.wantNoBranch(branch)
	b.prProvider()
	b.ok("pr", "create", "--milestone", "M-1", "--dry-run")
	wantOutput(t, b.errOut, "would refuse: M-1's recorded head")

	// A stale branch on the remote is not adopted either.
	a.push("main:refs/heads/" + branch)
	b.refusesBranch(branch, "was found neither here nor on origin")
	b.wantNoBranch(branch)
	if claims := b.claims(); len(claims) != 0 {
		t.Errorf("claims = %+v", claims)
	}
}

func TestConnectedCloneLeavesADirtyBranchAlone(t *testing.T) {
	t.Parallel()
	a, b, branch := startedElsewhere(t)
	a.push(branch)
	b.ok("milestone", "reconcile", "M-1")
	a.commitOn(branch, "more.txt")
	a.push(branch)
	gitIn(t, b.dir, "switch", "-q", branch)
	b.write("T-1.txt", "unfinished\n")
	tip := b.tip(branch)

	_, err := b.command("milestone", "reconcile", "M-1")

	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("reconcile: %v", err)
	}
	wantOutput(t, err.Error(), "could not be fast-forwarded", "uncommitted changes", "T-1.txt")
	if b.tip(branch) != tip || b.read("T-1.txt") != "unfinished\n" {
		t.Error("the dirty branch was touched")
	}
}

func TestConnectedCloneReportsAFetchFailure(t *testing.T) {
	t.Parallel()
	a, b, branch := startedElsewhere(t)
	if err := os.Rename(a.bare, a.bare+".gone"); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{{"milestone", "reconcile", "M-1"}, {"milestone", "reconcile", "M-1", "--accept"}} {
		out, err := a.command(args...)
		if !errors.Is(err, errs.ErrNeedsHuman) {
			t.Fatalf("%v: %v", args, err)
		}
		wantOutput(t, err.Error(), "could not fetch origin/"+branch)
		if strings.Contains(out, "state:") {
			t.Errorf("%v reported drift:\n%s", args, out)
		}
	}
	b.wantNoBranch(branch)
}

// A branch without commits is not on the remote, so its record stands for it.
func TestConnectedCloneRecreatesAnUnstartedBranch(t *testing.T) {
	t.Parallel()
	a := newLoopClone(t, 1)
	a.fake.behave = func(_ context.Context, taskID string) (harness.Result, error) {
		a.ok("task", "status", taskID, "BLOCKED", "--reason", "later")
		return harness.Result{Completed: true, Subtype: "success"}, nil
	}
	if _, err := a.command("loop", "--milestone", "M-1"); !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("first run: %v", err)
	}
	b := a.secondClone()
	b.ok("task", "status", "T-1", "TODO")

	b.ok("loop", "--milestone", "M-1")

	wantOutput(t, b.errOut, "at its recorded base")
	gitIn(t, b.dir, "cat-file", "-e", a.record().Branch+":T-1.txt")
}

func TestConnectedChainAndInitiativePullRequestFetch(t *testing.T) {
	t.Parallel()
	a, b, branch := startedElsewhere(t)
	a.ok("task", "status", "T-2", "CANCELLED")
	a.push(branch)

	wantOutput(t, b.ok("loop", "--initiative", "I-1", "--merge", "--dry-run"), "done_unmerged")
	b.wantNoBranch(branch)

	wantOutput(t, b.ok("loop", "--initiative", "I-1", "--merge"), "merged M-1 into ")
	if b.tip(branch) != a.tip(branch) {
		t.Error("the branch was not fetched")
	}
	b.prProvider()
	wantOutput(t, b.ok("pr", "create", "--initiative", "I-1"), "opened ")
}

func TestConnectedInitiativePullRequestRefusesAMissingHead(t *testing.T) {
	t.Parallel()
	a, b, branch := startedElsewhere(t)
	a.ok("task", "status", "T-2", "CANCELLED")
	gitIn(t, b.dir, "branch", "initiative", "main")
	rec := domain.InitiativeGit{Branch: "initiative", BaseCommit: b.tip("main")}
	if err := b.client().RecordInitiativeGit(t.Context(), 1, rec); err != nil {
		t.Fatal(err)
	}
	b.prProvider()

	_, err := b.command("pr", "create", "--initiative", "I-1")

	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("pr create: %v", err)
	}
	wantOutput(t, err.Error(), "its branch cannot be judged", "was found neither here nor on origin")
	wantOutput(t, b.ok("pr", "create", "--initiative", "I-1", "--force", "--dry-run"), "not included: M-1")
	b.wantNoBranch(branch)
}

func TestConnectedDriftToolsFetch(t *testing.T) {
	t.Parallel()
	a, b, branch := startedElsewhere(t)
	call := func(cs *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return toolText(res), res.IsError
	}
	cs, stop := b.mcp()
	defer stop()
	m1 := map[string]any{"milestone_id": "M-1"}

	for _, tool := range []string{"milestone_drift", "milestone_reconcile"} {
		text, failed := call(cs, tool, m1)
		if !failed || !strings.Contains(text, "remote.push_after_task") {
			t.Errorf("%s = %v, %s", tool, failed, text)
		}
	}
	b.wantNoBranch(branch)
	a.push(branch)
	if text, failed := call(cs, "milestone_drift", m1); failed || !strings.Contains(text, `"state":"unchanged"`) {
		t.Errorf("milestone_drift = %v, %s", failed, text)
	}
	if b.tip(branch) != a.tip(branch) {
		t.Error("the branch was not fetched")
	}
}

func TestLocalModeFetchesNoMilestoneBranch(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	branch := e.plan("M-1").Branch
	if out, err := e.loop("--milestone", "M-1"); err != nil {
		t.Fatalf("loop: %v\n%s", err, out)
	}
	// Fetched by the remote, as some git versions add a remote-tracking ref on a push to origin's path.
	gitIn(t, e.remote, "fetch", "-q", e.rt.WorkDir, branch+":"+branch)
	e.addTask("M-1", "more")
	if out, err := e.loop("--milestone", "M-1"); err != nil {
		t.Fatalf("second loop: %v\n%s", err, out)
	}
	e.mustRun("milestone", "reconcile", "M-1")
	e.mustRun("milestone", "merge", "M-1")

	if out := e.git("for-each-ref", "refs/remotes/origin/ralph/"); out != "" {
		t.Errorf("fetched %q", out)
	}
}
