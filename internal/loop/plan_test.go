package loop

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

type fakeHarness struct{}

func (fakeHarness) Name() string { return "fake" }

func (fakeHarness) Command(req harness.Request) []string {
	return []string{"fake-agent", "--model", req.Model}
}

func (fakeHarness) Run(context.Context, harness.Request) (harness.Result, error) {
	return harness.Result{}, nil
}

type env struct {
	svc *service.Service
	st  store.Store
	cfg *config.Config
	dir string
	iID int64
	mID int64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := t.Context()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p, err := store.EnsureImplicitProject(ctx, st, "Demo")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := service.New(st, service.Options{ProjectID: p.Project.ID})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatal(err)
	}
	loaded.Config.Project.Name = "Demo"
	i, err := svc.CreateInitiative(ctx, service.InitiativeInput{Title: "Single sign-on"})
	if err != nil {
		t.Fatal(err)
	}
	iID, _ := domain.ParseID(domain.KindInitiative, i.ID)
	m, err := svc.CreateMilestone(ctx, service.MilestoneInput{InitiativeID: iID, Title: "OIDC login"})
	if err != nil {
		t.Fatal(err)
	}
	mID, _ := domain.ParseID(domain.KindMilestone, m.ID)
	return &env{svc: svc, st: st, cfg: loaded.Config, dir: t.TempDir(), iID: iID, mID: mID}
}

// task creates a task in status, with position pos.
func (e *env) task(t *testing.T, title string, pos int, status domain.Status) int64 {
	t.Helper()
	ctx := t.Context()
	tv, err := e.svc.CreateTask(ctx, service.TaskInput{
		MilestoneID: e.mID, Title: title, Description: "do " + title, AcceptanceCriteria: title + " works", Position: pos,
	})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := domain.ParseID(domain.KindTask, tv.ID)
	path := map[domain.Status][]domain.Status{
		domain.StatusProposed:   nil,
		domain.StatusTodo:       {domain.StatusTodo},
		domain.StatusInProgress: {domain.StatusTodo, domain.StatusInProgress},
		domain.StatusBlocked:    {domain.StatusTodo, domain.StatusInProgress, domain.StatusBlocked},
	}[status]
	for _, to := range path {
		if _, err := e.svc.SetTaskStatus(ctx, id, to, "because"); err != nil {
			t.Fatalf("%s to %s: %v", title, to, err)
		}
	}
	return id
}

func (e *env) planner() Planner {
	return Planner{Service: e.svc, Config: e.cfg, ProjectDir: e.dir, Harness: fakeHarness{}}
}

func taskIDs(p Plan) []string {
	var ids []string
	for _, tv := range p.Tasks {
		ids = append(ids, tv.Title)
	}
	return ids
}

func hasWarning(p Plan, parts ...string) bool {
	return slices.ContainsFunc(p.Warnings, func(w string) bool {
		return !slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(w, part) })
	})
}

func TestPlan(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	e := newEnv(t)
	e.task(t, "todo late", 13, domain.StatusTodo)
	e.task(t, "progress late", 12, domain.StatusInProgress)
	e.task(t, "todo early", 11, domain.StatusTodo)
	e.task(t, "progress early", 10, domain.StatusInProgress)
	before, err := e.svc.ListTasks(ctx, service.TaskFilter{MilestoneID: e.mID})
	if err != nil {
		t.Fatal(err)
	}
	mBefore, err := e.svc.GetMilestone(ctx, e.mID)
	if err != nil {
		t.Fatal(err)
	}

	plan, err := e.planner().Plan(ctx, e.mID)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}

	want := []string{"progress early", "progress late", "todo early", "todo late"}
	if got := taskIDs(plan); !reflect.DeepEqual(got, want) {
		t.Errorf("tasks = %v, want %v", got, want)
	}
	if plan.Project != "Demo" {
		t.Errorf("Project = %q", plan.Project)
	}
	if plan.Initiative.Title != "Single sign-on" || plan.Milestone.Slug != "oidc-login" {
		t.Errorf("refs = %+v, %+v", plan.Initiative, plan.Milestone)
	}
	if plan.Branch != "ralph/oidc-login" {
		t.Errorf("Branch = %q", plan.Branch)
	}
	if plan.BaseBranch != "main" {
		t.Errorf("BaseBranch = %q", plan.BaseBranch)
	}
	if plan.MaxIterations != 50 {
		t.Errorf("MaxIterations = %d", plan.MaxIterations)
	}
	if plan.StallThreshold != e.cfg.Loop.StallThreshold || plan.CommitPerTask != e.cfg.Loop.CommitPerTask || plan.CommitTrailer != e.cfg.Git.CommitTrailer {
		t.Errorf("settings = %d %v %v", plan.StallThreshold, plan.CommitPerTask, plan.CommitTrailer)
	}
	if plan.Harness != "claude_code" {
		t.Errorf("Harness = %q", plan.Harness)
	}
	if plan.Model != e.cfg.Harness.ClaudeCode.Model {
		t.Errorf("Model = %q, want %q", plan.Model, e.cfg.Harness.ClaudeCode.Model)
	}
	if want := []string{"fake-agent", "--model", plan.Model}; !reflect.DeepEqual(plan.Command, want) {
		t.Errorf("Command = %v, want %v", plan.Command, want)
	}
	if !strings.Contains(plan.FirstPrompt, "Iteration 1 of at most 50.") || !strings.Contains(plan.FirstPrompt, "progress early") {
		t.Errorf("FirstPrompt = %q", plan.FirstPrompt)
	}
	if len(plan.Warnings) != 0 {
		t.Errorf("Warnings = %v", plan.Warnings)
	}

	after, err := e.svc.ListTasks(ctx, service.TaskFilter{MilestoneID: e.mID})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Errorf("tasks changed:\nbefore %+v\nafter  %+v", before, after)
	}
	mAfter, err := e.svc.GetMilestone(ctx, e.mID)
	if err != nil {
		t.Fatal(err)
	}
	if mAfter.Branch != "" || mAfter.BaseCommit != mBefore.BaseCommit || mAfter.HeadCommit != mBefore.HeadCommit {
		t.Errorf("git record changed: %+v", mAfter)
	}
}

func TestPlanWithoutHarness(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.task(t, "a", 0, domain.StatusTodo)
	p := e.planner()
	p.Harness = nil
	plan, err := p.Plan(t.Context(), e.mID)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Command) != 0 {
		t.Errorf("Command = %v", plan.Command)
	}
}

func TestPlanWarnings(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.task(t, "proposed one", 0, domain.StatusProposed)
	e.task(t, "proposed two", 1, domain.StatusProposed)
	e.task(t, "blocked one", 2, domain.StatusBlocked)
	e.task(t, "todo one", 3, domain.StatusTodo)
	e.task(t, "todo two", 4, domain.StatusTodo)
	e.cfg.Loop.MaxIterations = 1

	plan, err := e.planner().Plan(t.Context(), e.mID)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := taskIDs(plan), []string{"todo one", "todo two"}; !reflect.DeepEqual(got, want) {
		t.Errorf("tasks = %v, want %v", got, want)
	}
	if len(plan.Warnings) != 3 {
		t.Fatalf("Warnings = %q, want three", plan.Warnings)
	}
	if !hasWarning(plan, "2 PROPOSED", "/ralph:articulate M-") {
		t.Errorf("no PROPOSED warning in %q", plan.Warnings)
	}
	if !hasWarning(plan, "1 BLOCKED", "unblock them") {
		t.Errorf("no BLOCKED warning in %q", plan.Warnings)
	}
	if !hasWarning(plan, "2 loopable tasks", "loop.max_iterations (1)") {
		t.Errorf("no max_iterations warning in %q", plan.Warnings)
	}
}

func TestNothingToLoop(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.task(t, "later", 0, domain.StatusProposed)

	_, err := e.planner().Plan(t.Context(), e.mID)
	if !errors.Is(err, ErrNothingToLoop) {
		t.Fatalf("err = %v, want ErrNothingToLoop", err)
	}
	if want := "nothing to loop: no IN_PROGRESS or TODO tasks"; err.Error() != want {
		t.Errorf("message = %q, want %q", err, want)
	}

	p := e.planner()
	p.WarnOnly = true
	plan, err := p.Plan(t.Context(), e.mID)
	if err != nil {
		t.Fatalf("WarnOnly: %v", err)
	}
	if len(plan.Tasks) != 0 || plan.FirstPrompt != "" {
		t.Errorf("plan = %+v", plan)
	}
	if !hasWarning(plan, "1 PROPOSED") {
		t.Errorf("Warnings = %q", plan.Warnings)
	}
}

func TestPlanRecordedBranchWins(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.task(t, "a", 0, domain.StatusTodo)
	if err := e.svc.RecordMilestoneGit(t.Context(), e.mID, domain.MilestoneGit{Branch: "feature/custom", BaseCommit: strings.Repeat("a", 40)}); err != nil {
		t.Fatal(err)
	}
	plan, err := e.planner().Plan(t.Context(), e.mID)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Branch != "feature/custom" {
		t.Errorf("Branch = %q", plan.Branch)
	}
}

func TestPlanRefusesArchivedInitiative(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.task(t, "a", 0, domain.StatusTodo)
	if _, err := e.svc.ArchiveInitiative(t.Context(), e.iID, service.DocumentChoice{}); err != nil {
		t.Fatal(err)
	}
	_, err := e.planner().Plan(t.Context(), e.mID)
	if !errors.Is(err, service.ErrArchived) {
		t.Fatalf("err = %v, want ErrArchived", err)
	}
}

func TestPlanDependenciesHook(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.task(t, "a", 0, domain.StatusTodo)
	calls := 0
	hook := func(context.Context, int64) ([]string, error) {
		calls++
		return []string{"M-1 is not merged", "M-2 is not merged"}, nil
	}

	p := e.planner()
	p.Dependencies = hook
	_, err := p.Plan(t.Context(), e.mID)
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want ErrNeedsHuman", err)
	}
	for _, msg := range []string{"M-1 is not merged", "M-2 is not merged"} {
		if !strings.Contains(err.Error(), msg) {
			t.Errorf("error %q lacks %q", err, msg)
		}
	}

	calls = 0
	p.Force = true
	if _, err := p.Plan(t.Context(), e.mID); err != nil {
		t.Errorf("Force: %v", err)
	}
	if calls != 0 {
		t.Errorf("Force called the hook %d times", calls)
	}

	p.Force, p.WarnOnly = false, true
	plan, err := p.Plan(t.Context(), e.mID)
	if err != nil {
		t.Fatalf("WarnOnly: %v", err)
	}
	if !slices.Equal(plan.Warnings, []string{"M-1 is not merged", "M-2 is not merged"}) {
		t.Errorf("Warnings = %q", plan.Warnings)
	}

	boom := errors.New("boom")
	p.WarnOnly = false
	p.Dependencies = func(context.Context, int64) ([]string, error) { return nil, boom }
	if _, err := p.Plan(t.Context(), e.mID); !errors.Is(err, boom) {
		t.Errorf("hook error: %v", err)
	}
}

// oneOff creates a TODO one-off and returns its hidden milestone ID and task ID.
func (e *env) oneOff(t *testing.T, title string) (int64, string) {
	t.Helper()
	ctx := t.Context()
	v, err := e.svc.CreateOneOff(ctx, service.OneOffInput{Title: title, Description: "do " + title, AcceptanceCriteria: title + " works"})
	if err != nil {
		t.Fatal(err)
	}
	w, err := e.svc.WithImplicit().ResolveWork(ctx, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	return w.MilestoneID, v.ID
}

func TestPlanOneOffBranch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	mid, tid := e.oneOff(t, "Fix login bug")
	plan, err := Planner{Service: e.svc.WithImplicit(), Config: e.cfg, ProjectDir: e.dir, Harness: fakeHarness{}}.Plan(t.Context(), mid)
	if err != nil {
		t.Fatal(err)
	}
	want := "ralph/" + strings.ToLower(tid) + "-fix-login-bug"
	if plan.Branch != want {
		t.Errorf("Branch = %q, want %q", plan.Branch, want)
	}
	if plan.Milestone.ID != tid || plan.Initiative.ID != tid {
		t.Errorf("refs = %+v, %+v; want %s", plan.Initiative, plan.Milestone, tid)
	}
}

func TestPlanOneOffRecordedBranchWins(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	mid, _ := e.oneOff(t, "Fix login bug")
	if err := e.svc.WithImplicit().RecordMilestoneGit(t.Context(), mid, domain.MilestoneGit{Branch: "feature/custom", BaseCommit: strings.Repeat("a", 40)}); err != nil {
		t.Fatal(err)
	}
	plan, err := Planner{Service: e.svc.WithImplicit(), Config: e.cfg, ProjectDir: e.dir, Harness: fakeHarness{}}.Plan(t.Context(), mid)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Branch != "feature/custom" {
		t.Errorf("Branch = %q", plan.Branch)
	}
}

func TestPlanTwoOneOffsSameTitleDifferentBranches(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	m1, _ := e.oneOff(t, "Fix typo")
	m2, _ := e.oneOff(t, "Fix typo")
	p := Planner{Service: e.svc.WithImplicit(), Config: e.cfg, ProjectDir: e.dir, Harness: fakeHarness{}}
	a, err := p.Plan(t.Context(), m1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Plan(t.Context(), m2)
	if err != nil {
		t.Fatal(err)
	}
	if a.Branch == b.Branch {
		t.Errorf("both branches are %q", a.Branch)
	}
}
