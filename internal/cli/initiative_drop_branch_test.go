package cli

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/service"
)

const (
	dropBranch  = "ralph/initiative/plan"
	droppedLine = "dropped initiative branch " + dropBranch + " of I-1; the git branch is kept\n"
	unmergedM1  = "now unmerged: M-1\ntheir branches build on one another, so per-milestone pull requests will include earlier commits\n"
)

// recordBranch gives I-1 an initiative branch at main's tip.
func (e *loopEnv) recordBranch() {
	e.t.Helper()
	g := domain.InitiativeGit{Branch: dropBranch, BaseCommit: e.git("rev-parse", "main")}
	e.git("branch", dropBranch, "main")
	if err := e.service().RecordInitiativeGit(e.t.Context(), 1, g); err != nil {
		e.t.Fatal(err)
	}
}

// newDropEnv has M-1 merged into the initiative branch and not into main.
func newDropEnv(t *testing.T) *mergeEnv {
	t.Helper()
	e := newMergeEnv(t)
	e.recordBranch()
	e.mustRun("milestone", "merge", "M-1")
	return e
}

func (e *loopEnv) assertDropped(want bool) {
	e.t.Helper()
	g := e.initiativeGit()
	if want && g != (domain.InitiativeGit{}) {
		e.t.Errorf("still recorded: %+v", g)
	}
	if !want && (g.Branch != dropBranch || g.BaseCommit == "") {
		e.t.Errorf("record = %+v, want it kept", g)
	}
}

func TestInitiativeDropBranchWithoutBranch(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	if out := e.mustRun("initiative", "drop-branch", "I-1"); out != "I-1 has no initiative branch\n" {
		t.Errorf("output = %q", out)
	}
	out := e.mustRun("initiative", "drop-branch", "I-1", "--json")
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("JSON %q: %v", out, err)
	}
	if res["initiative"] != "I-1" || res["branch"] != "" || res["dropped"] != false {
		t.Errorf("JSON = %s", out)
	}
	for _, key := range []string{"unmerged", "recorded_merged"} {
		if u, ok := res[key].([]any); !ok || len(u) != 0 {
			t.Errorf("%s = %v, want an empty array", key, res[key])
		}
	}
}

func TestInitiativeDropBranchUnused(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.recordBranch()
	tip := e.git("rev-parse", dropBranch)
	if out := e.mustRun("initiative", "drop-branch", "I-1"); out != droppedLine {
		t.Errorf("output = %q", out)
	}
	e.assertDropped(true)
	if got := e.git("rev-parse", dropBranch); got != tip {
		t.Errorf("git branch = %s, want %s", got, tip)
	}
}

func TestInitiativeDropBranchRefusesThenForces(t *testing.T) {
	t.Parallel()
	e := newDropEnv(t)
	out, err := e.run("initiative", "drop-branch", "I-1")
	if !errors.Is(err, errs.ErrNeedsHuman) || out != "" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	mustContain(t, err.Error(), dropBranch, "main lacks", "unmerged milestones: M-1",
		e.git("rev-parse", "--short=12", dropBranch), "--force")
	e.assertDropped(false)

	out = e.mustRun("initiative", "drop-branch", "I-1", "--force", "--json")
	var res struct {
		Initiative string   `json:"initiative"`
		Branch     string   `json:"branch"`
		Dropped    bool     `json:"dropped"`
		Unmerged   []string `json:"unmerged"`
		Recorded   []string `json:"recorded_merged"`
	}
	dec := json.NewDecoder(strings.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&res); err != nil {
		t.Fatalf("JSON %q: %v", out, err)
	}
	if res.Initiative != "I-1" || res.Branch != dropBranch || !res.Dropped || !slices.Equal(res.Unmerged, []string{"M-1"}) {
		t.Errorf("JSON = %s", out)
	}
	e.assertDropped(true)
	if e.git("branch", "--list", dropBranch) == "" {
		t.Error("the git branch is gone")
	}
}

func TestInitiativeDropBranchForceText(t *testing.T) {
	t.Parallel()
	e := newDropEnv(t)
	if out := e.mustRun("initiative", "drop-branch", "I-1", "--force"); out != droppedLine+unmergedM1 {
		t.Errorf("output = %q", out)
	}
}

func TestInitiativeDropBranchAfterBaseHasTheWork(t *testing.T) {
	t.Parallel()
	for name, merge := range map[string]func(e *mergeEnv){
		"fast-forward": func(e *mergeEnv) { e.git("merge", "--quiet", "--ff-only", dropBranch) },
		"squash": func(e *mergeEnv) {
			e.git("merge", "--quiet", "--squash", dropBranch)
			e.git("commit", "--quiet", "-m", "squash\n\nRalph-Task: T-1")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDropEnv(t)
			merge(e)
			if out := e.mustRun("initiative", "drop-branch", "I-1"); out != droppedLine {
				t.Errorf("output = %q", out)
			}
			e.assertDropped(true)
		})
	}
}

// addCommitless adds M-2, DONE with no commits of its own on a branch at the
// initiative branch's tip.
func (e *loopEnv) addCommitless() {
	e.t.Helper()
	ctx, svc := e.t.Context(), e.service()
	m, err := svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: 1, Title: "Empty"})
	if err != nil {
		e.t.Fatal(err)
	}
	mid, err := domain.ParseID(domain.KindMilestone, m.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	tv, err := svc.CreateTask(ctx, service.TaskInput{MilestoneID: mid, Title: "Nothing", Description: "d", AcceptanceCriteria: "c"})
	if err != nil {
		e.t.Fatal(err)
	}
	tid, err := domain.ParseID(domain.KindTask, tv.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, s := range []domain.Status{domain.StatusTodo, domain.StatusInProgress, domain.StatusDone} {
		if _, err := svc.SetTaskStatus(ctx, tid, s, "r"); err != nil {
			e.t.Fatal(err)
		}
	}
	tip := e.git("rev-parse", dropBranch)
	e.git("branch", "ralph/empty", tip)
	if err := svc.RecordMilestoneGit(ctx, mid, domain.MilestoneGit{Branch: "ralph/empty", BaseCommit: tip, HeadCommit: tip}); err != nil {
		e.t.Fatal(err)
	}
}

func TestInitiativeDropBranchRecordsCommitless(t *testing.T) {
	t.Parallel()
	e := newDropEnv(t)
	e.addCommitless()
	e.git("merge", "--quiet", "--squash", dropBranch)
	e.git("commit", "--quiet", "-m", "squash\n\nRalph-Task: T-1")
	if out := e.mustRun("initiative", "drop-branch", "I-1"); out != droppedLine+"recorded merged: M-2\n" {
		t.Errorf("output = %q", out)
	}
	e.assertDropped(true)
}

func TestInitiativeDropBranchMissingBranch(t *testing.T) {
	t.Parallel()
	e := newDropEnv(t)
	e.git("branch", "--quiet", "-D", dropBranch)
	_, err := e.run("initiative", "drop-branch", "I-1")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v", err)
	}
	mustContain(t, err.Error(), "does not exist locally", "--force")
	e.assertDropped(false)

	want := "dropped initiative branch " + dropBranch + " of I-1; it does not exist locally\nnow unmerged: M-1\n"
	if out := e.mustRun("initiative", "drop-branch", "I-1", "--force"); !strings.HasPrefix(out, want) {
		t.Errorf("output = %q", out)
	}
	e.assertDropped(true)
}

func TestInitiativeDropBranchRefusesRunningLoop(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.recordBranch()
	path := config.LoopLockPath(e.rt.WorkDir, &config.Config{})
	lock, err := looplock.Acquire(path, "milestone M-9")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	for _, args := range [][]string{{"initiative", "drop-branch", "I-1"}, {"initiative", "drop-branch", "I-1", "--force"}} {
		_, err := e.run(args...)
		if err == nil || errors.Is(err, errs.ErrNeedsHuman) {
			t.Fatalf("%v: err = %v, want a plain error", args, err)
		}
		mustContain(t, err.Error(), "loop holds "+path, "M-9", "wait for it to finish")
	}
	e.assertDropped(false)
}

func TestInitiativeDropBranchRefusesArchived(t *testing.T) {
	t.Parallel()
	e := newMergeEnv(t)
	e.recordBranch()
	e.mustRun("initiative", "archive", "I-1")
	_, err := e.run("initiative", "drop-branch", "I-1", "--force")
	if err == nil || !strings.Contains(err.Error(), "archived") {
		t.Errorf("err = %v", err)
	}
	e.assertDropped(false)
}

func TestMilestoneReviewAfterDropBranch(t *testing.T) {
	t.Parallel()
	e := newPREnv(t)
	e.git("switch", "--quiet", "main")
	e.recordBranch()
	e.mustRun("milestone", "merge", "M-1")
	if _, err := e.create(); !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("pr create with a branch: %v", err)
	}
	e.mustRun("initiative", "drop-branch", "I-1", "--force")

	if out := e.mustCreate(); out != "opened "+prURL+"\n" {
		t.Errorf("pr create = %q", out)
	}
	if got, want := e.fake.apiCalls(), []string{"FindOpen " + e.branch + " main", "Create"}; !slices.Equal(got, want) {
		t.Errorf("API calls = %q, want %q", got, want)
	}
	out := e.mustRun("milestone", "merge", "M-1")
	mustContain(t, out, "merged M-1 into main: ", "recorded as merged")
	if e.git("rev-parse", "main") != e.git("rev-parse", e.branch) {
		t.Error("main did not move to the milestone branch")
	}
}
