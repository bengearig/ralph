package loop

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

var doneSteps = []domain.Status{domain.StatusTodo, domain.StatusInProgress, domain.StatusDone}

// newDepEnv creates a repository on main with one commit, in the directory of
// milestone M-1.
func newDepEnv(t *testing.T) *env {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	e := newEnv(t)
	e.dir = readmeRepo.Restore(t)
	return e
}

// depMilestone adds a milestone with one task driven through the given statuses.
func (e *env) depMilestone(t *testing.T, title string, to ...domain.Status) int64 {
	t.Helper()
	ctx := t.Context()
	m, err := e.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: e.iID, Title: title})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := domain.ParseID(domain.KindMilestone, m.ID)
	tv, err := e.svc.CreateTask(ctx, service.TaskInput{MilestoneID: id, Title: title + " task", Description: "d", AcceptanceCriteria: "c"})
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := domain.ParseID(domain.KindTask, tv.ID)
	for _, s := range to {
		if _, err := e.svc.SetTaskStatus(ctx, tid, s, "r"); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

// depBranch records a branch with one commit beyond main for the milestone.
func (e *env) depBranch(t *testing.T, id int64, branch string) {
	t.Helper()
	base := gitCmd(t, e.dir, "rev-parse", "main")
	gitCmd(t, e.dir, "switch", "--quiet", "-c", branch)
	commitFile(t, e.dir, branch[strings.LastIndex(branch, "/")+1:]+".txt")
	head := gitCmd(t, e.dir, "rev-parse", "HEAD")
	gitCmd(t, e.dir, "switch", "--quiet", "main")
	if err := e.svc.RecordMilestoneGit(t.Context(), id, domain.MilestoneGit{Branch: branch, BaseCommit: base, HeadCommit: head}); err != nil {
		t.Fatal(err)
	}
}

func (e *env) dependOn(t *testing.T, ids ...int64) {
	t.Helper()
	if _, err := e.svc.UpdateMilestone(t.Context(), e.mID, service.MilestonePatch{DependsOn: &ids}); err != nil {
		t.Fatal(err)
	}
}

func (e *env) check(t *testing.T) []DependencyFinding {
	t.Helper()
	fs, err := DependencyCheck(t.Context(), e.svc, e.cfg, e.dir, e.mID)
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func TestDependencyCheckMatrix(t *testing.T) {
	t.Parallel()
	e := newDepEnv(t)
	cancelled := e.depMilestone(t, "Cancelled", domain.StatusCancelled)
	running := e.depMilestone(t, "Running", domain.StatusTodo, domain.StatusInProgress)
	merged := e.depMilestone(t, "Merged", doneSteps...)
	e.depBranch(t, merged, "ralph/merged")
	gitCmd(t, e.dir, "merge", "--quiet", "--ff-only", "ralph/merged")
	ahead := e.depMilestone(t, "Ahead", doneSteps...)
	e.depBranch(t, ahead, "ralph/ahead")
	unrecorded := e.depMilestone(t, "Unrecorded", doneSteps...)
	gitCmd(t, e.dir, "branch", "ralph/unrecorded")
	gone := e.depMilestone(t, "Gone", doneSteps...)
	e.depBranch(t, gone, "ralph/gone")
	gitCmd(t, e.dir, "branch", "-D", "ralph/gone")
	e.dependOn(t, gone, unrecorded, ahead, merged, running, cancelled)

	fs := e.check(t)
	bin := names.Binary
	want := []DependencyFinding{
		{ID: "M-2", Satisfied: true, State: DependencyCancelled},
		{ID: "M-3", State: DependencyNotDone, Reason: "is IN_PROGRESS, not DONE", Fix: bin + " loop --milestone M-3"},
		{ID: "M-4", Satisfied: true, State: DependencySatisfied},
		{ID: "M-5", State: DependencyNotMerged, Reason: "branch ralph/ahead is not merged into main", Fix: bin + " milestone merge M-5"},
		{ID: "M-6", State: DependencyUnknown, Reason: "its merge cannot be confirmed: no git record, or its branch is missing", Fix: bin + " milestone reconcile M-6, or use --force"},
		{ID: "M-7", State: DependencyUnknown, Reason: "its merge cannot be confirmed: no git record, or its branch is missing", Fix: bin + " milestone reconcile M-7, or use --force"},
	}
	if len(fs) != len(want) {
		t.Fatalf("findings = %+v", fs)
	}
	for i, w := range want {
		if fs[i] != w {
			t.Errorf("finding %d = %+v; want %+v", i, fs[i], w)
		}
	}
	wantMsg := "M-1 depends on M-5, which branch ralph/ahead is not merged into main; " + bin + " milestone merge M-5"
	if got := fs[3].Message("M-1"); got != wantMsg {
		t.Errorf("message = %q", got)
	}
	if got := Unsatisfied(fs); len(got) != 4 {
		t.Errorf("unsatisfied = %+v", got)
	}
	if got := DependencyMessages("M-1", fs); len(got) != 4 || !strings.Contains(got[0], "M-3") {
		t.Errorf("messages = %q", got)
	}
}

func TestDependencyCheckNoDependenciesSkipsGit(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	e := newEnv(t)
	fs, err := DependencyCheck(t.Context(), e.svc, e.cfg, e.dir, e.mID)
	if err != nil || fs == nil || len(fs) != 0 {
		t.Fatalf("findings = %#v, err = %v", fs, err)
	}
	unmet, err := UnmetDependencies(t.Context(), e.svc, e.cfg, e.dir, e.mID)
	if err != nil || len(unmet) != 0 {
		t.Fatalf("unmet = %q, err = %v", unmet, err)
	}

	// A dependency that is not DONE needs no repository either.
	running := e.depMilestone(t, "Running", domain.StatusTodo, domain.StatusInProgress)
	e.dependOn(t, running)
	if fs := e.check(t); len(fs) != 1 || fs[0].State != DependencyNotDone {
		t.Errorf("findings = %+v", fs)
	}
}

func TestDependencyCheckNeedsRepository(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	e := newEnv(t)
	dep := e.depMilestone(t, "Dep", doneSteps...)
	e.dependOn(t, dep)
	_, err := DependencyCheck(t.Context(), e.svc, e.cfg, e.dir, e.mID)
	if err == nil || err.Error() != "checking dependencies needs a git repository" {
		t.Fatalf("err = %v", err)
	}
}

func TestDependencyCheckStaleBase(t *testing.T) {
	t.Parallel()
	e := newDepEnv(t)
	bare := t.TempDir()
	gitCmd(t, bare, "init", "--quiet", "--bare")
	gitCmd(t, e.dir, "remote", "add", "origin", bare)
	gitCmd(t, e.dir, "push", "--quiet", "origin", "main")
	oldMain := gitCmd(t, e.dir, "rev-parse", "main")

	local := e.depMilestone(t, "Local", doneSteps...)
	e.depBranch(t, local, "ralph/local")
	gitCmd(t, e.dir, "merge", "--quiet", "--no-ff", "-m", "Merge local", "ralph/local")
	remoteOnly := e.depMilestone(t, "Remote only", doneSteps...)
	e.depBranch(t, remoteOnly, "ralph/remote-only")
	nowhere := e.depMilestone(t, "Nowhere", doneSteps...)
	e.depBranch(t, nowhere, "ralph/nowhere")
	e.dependOn(t, local, remoteOnly, nowhere)

	gitCmd(t, e.dir, "merge", "--quiet", "--no-ff", "-m", "Merge remote only", "ralph/remote-only")
	gitCmd(t, e.dir, "push", "--quiet", "origin", "main")
	gitCmd(t, e.dir, "reset", "--quiet", "--hard", oldMain)
	gitCmd(t, e.dir, "merge", "--quiet", "--no-ff", "-m", "Merge local again", "ralph/local")
	trackedBefore := gitCmd(t, e.dir, "rev-parse", "refs/remotes/origin/main")
	remoteHead := gitCmd(t, bare, "rev-parse", "main")

	fs := e.check(t)
	if len(fs) != 3 || fs[0].State != DependencySatisfied || !fs[0].Satisfied {
		t.Fatalf("findings = %+v", fs)
	}
	stale := fs[1]
	wantStale := DependencyFinding{ID: "M-3", State: DependencyBaseStale, Reason: "is merged into origin/main, but local main is behind", Fix: names.Binary + " sync"}
	if stale != wantStale {
		t.Errorf("stale finding = %+v, want %+v", stale, wantStale)
	}
	if strings.Contains(stale.Message("M-1"), "milestone merge") {
		t.Errorf("message = %q", stale.Message("M-1"))
	}
	if fs[2].State != DependencyNotMerged || fs[2].Fix != names.Binary+" milestone merge M-4" {
		t.Errorf("nowhere finding = %+v", fs[2])
	}
	if got := gitCmd(t, e.dir, "rev-parse", "refs/remotes/origin/main"); got != trackedBefore {
		t.Errorf("remote-tracking ref moved: %s -> %s", trackedBefore, got)
	}
	if got := gitCmd(t, bare, "rev-parse", "main"); got != remoteHead {
		t.Errorf("remote changed: %s -> %s", remoteHead, got)
	}

	gitCmd(t, e.dir, "update-ref", "-d", "refs/remotes/origin/main")
	fs = e.check(t)
	if fs[1].State != DependencyNotMerged || fs[1].Fix != names.Binary+" milestone merge M-3" {
		t.Errorf("without remote-tracking ref = %+v", fs[1])
	}
}

func TestPlanDependencies(t *testing.T) {
	t.Parallel()
	e := newDepEnv(t)
	ctx := t.Context()
	e.task(t, "work", 0, domain.StatusTodo)
	ahead := e.depMilestone(t, "Ahead", doneSteps...)
	e.depBranch(t, ahead, "ralph/ahead")
	running := e.depMilestone(t, "Running", domain.StatusTodo, domain.StatusInProgress)
	e.dependOn(t, ahead, running)
	branchBefore := gitCmd(t, e.dir, "branch", "--show-current")
	branchesBefore := gitCmd(t, e.dir, "branch", "--list")

	p := e.planner()
	p.Dependencies = PlanDependencies(e.svc, e.cfg, e.dir)
	_, err := p.Plan(ctx, e.mID)
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{
		"M-1 depends on M-2, which branch ralph/ahead is not merged into main; " + names.Binary + " milestone merge M-2",
		"M-1 depends on M-3, which is IN_PROGRESS, not DONE; " + names.Binary + " loop --milestone M-3",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if got := gitCmd(t, e.dir, "branch", "--show-current"); got != branchBefore || gitCmd(t, e.dir, "branch", "--list") != branchesBefore {
		t.Errorf("git changed: on %q", got)
	}

	p.Force = true
	if plan, err := p.Plan(ctx, e.mID); err != nil || len(plan.Warnings) != 0 {
		t.Errorf("Force: %v %v", plan.Warnings, err)
	}

	p.Force, p.WarnOnly = false, true
	plan, err := p.Plan(ctx, e.mID)
	if err != nil {
		t.Fatalf("WarnOnly: %v", err)
	}
	if !hasWarning(plan, "M-2", "milestone merge M-2") || !hasWarning(plan, "M-3", "not DONE") {
		t.Errorf("warnings = %q", plan.Warnings)
	}

	gitCmd(t, e.dir, "merge", "--quiet", "--ff-only", "ralph/ahead")
	e.dependOn(t, ahead)
	p.WarnOnly = false
	if plan, err := p.Plan(ctx, e.mID); err != nil || len(plan.Warnings) != 0 {
		t.Errorf("satisfied: %v %v", plan.Warnings, err)
	}
}

// otherDependent adds a milestone of another initiative depending on ids.
func (e *env) otherDependent(t *testing.T, ids ...int64) int64 {
	t.Helper()
	ctx := t.Context()
	i, err := e.svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Billing"})
	if err != nil {
		t.Fatal(err)
	}
	iID, _ := domain.ParseID(domain.KindInitiative, i.ID)
	m, err := e.svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: iID, Title: "Invoices", DependsOn: ids})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := domain.ParseID(domain.KindMilestone, m.ID)
	return id
}

// recordInitiativeBranch creates the branch of the env's initiative at main.
func (e *env) recordInitiativeBranch(t *testing.T) {
	t.Helper()
	tip := gitCmd(t, e.dir, "rev-parse", "main")
	gitCmd(t, e.dir, "branch", testInitiativeBranch, tip)
	g := domain.InitiativeGit{Branch: testInitiativeBranch, BaseCommit: tip}
	if err := e.svc.RecordInitiativeGit(t.Context(), e.iID, g); err != nil {
		t.Fatal(err)
	}
}

// mergeIntoInitiative fast-forwards the initiative branch to branch.
func (e *env) mergeIntoInitiative(t *testing.T, branch string) {
	t.Helper()
	gitCmd(t, e.dir, "switch", "--quiet", testInitiativeBranch)
	gitCmd(t, e.dir, "merge", "--quiet", "--ff-only", branch)
	gitCmd(t, e.dir, "switch", "--quiet", "main")
}

func (e *env) checkFor(t *testing.T, dependent int64) DependencyFinding {
	t.Helper()
	fs, err := DependencyCheck(t.Context(), e.svc, e.cfg, e.dir, dependent)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 {
		t.Fatalf("findings = %+v", fs)
	}
	return fs[0]
}

func TestDependencyCheckInitiativeBranch(t *testing.T) {
	t.Parallel()
	for _, deleted := range []bool{false, true} {
		e := newDepEnv(t)
		e.recordInitiativeBranch(t)
		dep := e.depMilestone(t, "Dep", doneSteps...)
		e.depBranch(t, dep, "ralph/dep")
		e.dependOn(t, dep)
		other := e.otherDependent(t, dep)
		oneOff := *e
		oneOff.useOneOff(t, "Fix login")
		oneOff.dependOn(t, dep)

		bin := names.Binary
		notMerged := func(base string) DependencyFinding {
			return DependencyFinding{ID: "M-2", State: DependencyNotMerged,
				Reason: "branch ralph/dep is not merged into " + base, Fix: bin + " milestone merge M-2"}
		}
		if got := e.checkFor(t, e.mID); got != notMerged(testInitiativeBranch) {
			t.Errorf("same initiative, unmerged = %+v", got)
		}
		if got := e.checkFor(t, other); got != notMerged("main") {
			t.Errorf("other initiative, unmerged = %+v", got)
		}

		e.mergeIntoInitiative(t, "ralph/dep")
		if deleted {
			gitCmd(t, e.dir, "branch", "-D", "ralph/dep")
		}
		satisfied := DependencyFinding{ID: "M-2", Satisfied: true, State: DependencySatisfied}
		if got := e.checkFor(t, e.mID); got != satisfied {
			t.Errorf("deleted=%t: same initiative = %+v", deleted, got)
		}
		onBranch := DependencyFinding{ID: "M-2", State: DependencyNotMerged,
			Reason: "is on branch " + testInitiativeBranch + " and not yet in main",
			Fix:    "open and merge I-1's pull request from " + testInitiativeBranch + " into main"}
		if got := e.checkFor(t, other); got != onBranch {
			t.Errorf("deleted=%t: other initiative = %+v", deleted, got)
		}
		if got := oneOff.checkFor(t, oneOff.mID); got != onBranch {
			t.Errorf("deleted=%t: one-off = %+v", deleted, got)
		}

		gitCmd(t, e.dir, "merge", "--quiet", "--no-ff", "-m", "merge initiative", testInitiativeBranch)
		for name, got := range map[string]DependencyFinding{
			"same initiative":  e.checkFor(t, e.mID),
			"other initiative": e.checkFor(t, other),
			"one-off":          oneOff.checkFor(t, oneOff.mID),
		} {
			if got != satisfied {
				t.Errorf("deleted=%t: %s after reaching main = %+v", deleted, name, got)
			}
		}
	}
}

func TestDependencyCheckMissingInitiativeBranch(t *testing.T) {
	t.Parallel()
	e := newDepEnv(t)
	e.recordInitiativeBranch(t)
	dep := e.depMilestone(t, "Dep", doneSteps...)
	e.depBranch(t, dep, "ralph/dep")
	other := e.otherDependent(t, dep)
	gitCmd(t, e.dir, "branch", "-D", testInitiativeBranch)

	if got := e.checkFor(t, other); got.State != DependencyNotMerged || got.Reason != "branch ralph/dep is not merged into main" {
		t.Errorf("unmerged = %+v", got)
	}
	gitCmd(t, e.dir, "merge", "--quiet", "--ff-only", "ralph/dep")
	if got := e.checkFor(t, other); !got.Satisfied {
		t.Errorf("merged = %+v", got)
	}
}

func TestDependencyCheckStaleRepositoryBaseWithInitiativeBranch(t *testing.T) {
	t.Parallel()
	e := newDepEnv(t)
	bare := t.TempDir()
	gitCmd(t, bare, "init", "--quiet", "--bare")
	gitCmd(t, e.dir, "remote", "add", "origin", bare)
	gitCmd(t, e.dir, "push", "--quiet", "origin", "main")
	oldMain := gitCmd(t, e.dir, "rev-parse", "main")
	e.recordInitiativeBranch(t)
	dep := e.depMilestone(t, "Dep", doneSteps...)
	e.depBranch(t, dep, "ralph/dep")
	e.dependOn(t, dep)
	other := e.otherDependent(t, dep)
	gitCmd(t, e.dir, "merge", "--quiet", "--no-ff", "-m", "merge dep", "ralph/dep")
	gitCmd(t, e.dir, "push", "--quiet", "origin", "main")
	gitCmd(t, e.dir, "reset", "--quiet", "--hard", oldMain)

	want := DependencyFinding{ID: "M-2", State: DependencyBaseStale,
		Reason: "is merged into origin/main, but local main is behind", Fix: names.Binary + " sync"}
	for name, id := range map[string]int64{"same initiative": e.mID, "other initiative": other} {
		if got := e.checkFor(t, id); got != want {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
}
