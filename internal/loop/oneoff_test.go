package loop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

var hiddenIDs = regexp.MustCompile(`\b[MI]-\d+\b`)

// useOneOff replaces the environment's milestone with a one-off task's hidden
// milestone, and its service with one that sees implicit rows.
func (e *env) useOneOff(t *testing.T, title string) service.TaskView {
	t.Helper()
	ctx := t.Context()
	tv, err := e.svc.CreateOneOff(ctx, service.OneOffInput{Title: title, Description: "do " + title, AcceptanceCriteria: title + " works"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := e.svc.ResolveWork(ctx, tv.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.svc = e.svc.WithImplicit()
	e.mID = w.MilestoneID
	return tv
}

func TestPlanOneOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tv := e.useOneOff(t, "Fix login")

	plan, err := e.planner().Plan(t.Context(), e.mID)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.OneOff || plan.Milestone.ID != tv.ID || plan.Initiative.ID != tv.ID || plan.Milestone.Title != "Fix login" {
		t.Errorf("plan refs = %+v %+v, one-off %t", plan.Initiative, plan.Milestone, plan.OneOff)
	}
	if want := "ralph/t-1-fix-login"; plan.Branch != want {
		t.Errorf("branch = %q, want %q", plan.Branch, want)
	}
	if plan.MilestoneID != e.mID {
		t.Errorf("MilestoneID = %d, want %d", plan.MilestoneID, e.mID)
	}
	b, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if m := hiddenIDs.Find(b); m != nil {
		t.Errorf("plan JSON has %s:\n%s", m, b)
	}
	if !strings.Contains(string(b), `"one_off":true`) {
		t.Errorf("plan JSON lacks one_off:\n%s", b)
	}
}

func TestPlanOneOffNothingToLoop(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	tv := e.useOneOff(t, "Fix login")
	id, _ := domain.ParseID(domain.KindTask, tv.ID)
	for _, to := range []domain.Status{domain.StatusInProgress, domain.StatusDone} {
		if _, err := e.svc.SetTaskStatus(t.Context(), id, to, "because"); err != nil {
			t.Fatal(err)
		}
	}
	_, err := e.planner().Plan(t.Context(), e.mID)
	if err == nil || !strings.Contains(err.Error(), tv.ID) || hiddenIDs.MatchString(err.Error()) {
		t.Errorf("err = %v, want ErrNothingToLoop naming %s only", err, tv.ID)
	}
}

func TestRunOneOff(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	tv := e.useOneOff(t, "Fix login")
	id, _ := domain.ParseID(domain.KindTask, tv.ID)

	out, err := e.run(t, t.Context(), doneSession(e, t))
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, e.out.String())
	}
	if out.StopReason != StopCompleted || !out.OneOff || out.Milestone != tv.ID || len(out.Done) != 1 || len(out.Commits) != 1 {
		t.Errorf("outcome = %+v", out)
	}
	if got := e.get(t, id); got.Status != string(domain.StatusDone) || got.Commit != out.Commits[0] {
		t.Errorf("task = %+v", got)
	}
	branch := "ralph/t-1-fix-login"
	log := gitCmd(t, e.dir, "log", "--format=%B", "main.."+branch)
	if !strings.Contains(log, "Ralph-Task: "+tv.ID) || !strings.Contains(log, tv.ID) {
		t.Errorf("log lacks the task ID and trailer:\n%s", log)
	}
	runs := filepath.Join(e.dir, names.ProjectDir, "runs")
	if entries, err := os.ReadDir(filepath.Join(runs, tv.ID)); err != nil || len(entries) != 2 {
		t.Errorf("run files = %v, %v", entries, err)
	}
	entries, err := os.ReadDir(runs)
	if err != nil || len(entries) != 1 {
		t.Errorf("runs = %v, %v", entries, err)
	}
	if m := hiddenIDs.FindString(e.out.String()); m != "" {
		t.Errorf("feed has %s:\n%s", m, e.out.String())
	}
	for _, l := range out.Logs {
		if hiddenIDs.MatchString(l) {
			t.Errorf("log path %s has a hidden ID", l)
		}
	}
}

func TestPromptOneOff(t *testing.T) {
	t.Parallel()
	data := promptData(baseTask())
	data.OneOff = true
	data.Initiative = Ref{ID: "T-7", Slug: "t-7-add-login", Title: "Add login"}
	data.Milestone = data.Initiative
	out := render(t, newEnv(t), data)
	mustHave := []string{"One-off task T-7: Add login", "`task_get` for T-7 to see", "## Your task: T-7 — Add login"}
	for _, want := range mustHave {
		if !strings.Contains(out, want) {
			t.Errorf("prompt lacks %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"milestone_get", "Initiative ", "Milestone "} {
		if strings.Contains(out, bad) {
			t.Errorf("prompt has %q:\n%s", bad, out)
		}
	}
	if m := hiddenIDs.FindString(out); m != "" {
		t.Errorf("prompt has %s:\n%s", m, out)
	}
}

func TestPromptRealWorkUnchanged(t *testing.T) {
	t.Parallel()
	out := render(t, newEnv(t), promptData(baseTask()))
	want := `Initiative I-1: Single sign-on
Milestone M-1: OIDC login
Branch: ralph/oidc-login
Iteration 2 of at most 50.
`
	if !strings.Contains(out, want) {
		t.Errorf("header changed:\n%s", out)
	}
	if !strings.Contains(out, "1. The task is already IN_PROGRESS. Call `task_get` for T-7 and `milestone_get` for M-1 to see\n   the latest state") {
		t.Errorf("step 1 changed:\n%s", out)
	}
	if strings.Contains(out, "One-off") {
		t.Errorf("prompt mentions a one-off:\n%s", out)
	}
}
