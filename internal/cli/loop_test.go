package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// loopFakes maps a project name to the fake harness its loop uses, so parallel
// tests share the one replacement of newLoopHarness.
var loopFakes sync.Map

func init() {
	newLoopHarness = func(cfg *config.Config, step config.Step) (harness.Harness, config.StepResolution, error) {
		h, ok := loopFakes.Load(cfg.Project.Name)
		if !ok {
			return nil, config.StepResolution{}, fmt.Errorf("no fake harness for project %q", cfg.Project.Name)
		}
		res, err := cfg.ResolveStep(step)
		return h.(*fakeLoopHarness), res, err
	}
}

// fakeLoopHarness completes the milestone's current task through a second
// root-command execution, as an agent's MCP server would.
type fakeLoopHarness struct {
	env *loopEnv
	// milestone is whose next task is worked; empty takes the prompt's task.
	milestone string
	// task names a one-off to work in place of the milestone's next task.
	task  string
	calls atomic.Int32
	// behave replaces the default of finishing the task as DONE.
	behave func(ctx context.Context, taskID string) (harness.Result, error)
	// session, when set, runs the whole session instead.
	session func(ctx context.Context, req harness.Request) (harness.Result, error)
}

func (h *fakeLoopHarness) Name() string { return "fake" }

func (h *fakeLoopHarness) Command(harness.Request) []string { return []string{"fake-agent", "--print"} }

func (h *fakeLoopHarness) Run(ctx context.Context, req harness.Request) (harness.Result, error) {
	h.calls.Add(1)
	if h.session != nil {
		return h.session(ctx, req)
	}
	var next service.TaskView
	if h.task != "" {
		next.ID = h.task
	} else if h.milestone == "" {
		_, rest, _ := strings.Cut(req.Prompt, "Your task: ")
		next.ID, _, _ = strings.Cut(rest, " ")
	} else if err := h.exec(ctx, &next, "task", "next", h.milestone, "--json"); err != nil {
		return harness.Result{}, err
	}
	if req.Transcript != nil {
		if _, err := fmt.Fprintf(req.Transcript, "{\"task\":%q}\n", next.ID); err != nil {
			return harness.Result{}, err
		}
	}
	if h.behave != nil {
		return h.behave(ctx, next.ID)
	}
	if err := h.finish(ctx, next.ID); err != nil {
		return harness.Result{}, err
	}
	return harness.Result{Completed: true, Subtype: "success", Turns: 1, CostUSD: 0.25}, nil
}

// finish writes a file for the task and sets it DONE.
func (h *fakeLoopHarness) finish(ctx context.Context, taskID string) error {
	if err := os.WriteFile(filepath.Join(h.env.rt.WorkDir, taskID+".txt"), []byte(taskID+"\n"), 0o644); err != nil {
		return err
	}
	return h.exec(ctx, nil, "task", "status", taskID, "DONE")
}

func (h *fakeLoopHarness) exec(ctx context.Context, into any, args ...string) error {
	var out, errOut bytes.Buffer
	rt := h.env.rt
	rt.Out, rt.Err = &out, &errOut
	if err := Execute(ctx, rt, args); err != nil {
		return fmt.Errorf("%v: %w (%s)", args, err, errOut.String())
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(out.Bytes(), into)
}

// loopEnv is a git repository with a bare remote and a ralph project holding
// initiative I-1 and milestone M-1.
type loopEnv struct {
	*planEnv
	remote string
	fake   *fakeLoopHarness
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "commit.gpgsign=false"}, args...)
	out, err := exec.CommandContext(context.Background(), "git", full...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newLoopEnv creates the project with tasks TODO tasks "task 1".. in M-1.
func newLoopEnv(t *testing.T, tasks int) *loopEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	rt, out, errOut := testRuntime(t)
	rt.Environ = []string{"RALPH_PROJECT__NAME=" + strings.ReplaceAll(t.Name(), "/", "_")}
	dir := rt.WorkDir
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "config", "user.name", "Test")
	gitIn(t, dir, "config", "user.email", "test@example.com")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
	initProject(t, rt)
	gitIn(t, dir, "add", "-A", "--", ".", ":(exclude)"+names.ProjectDir)
	gitIn(t, dir, "commit", "-q", "-m", "project files")

	remote := t.TempDir()
	gitIn(t, remote, "init", "-q", "--bare", "-b", "main")
	gitIn(t, dir, "remote", "add", "origin", remote)
	gitIn(t, dir, "push", "-q", "origin", "main")

	e := &loopEnv{planEnv: &planEnv{t: t, rt: rt, out: out, errOut: errOut}, remote: remote}
	e.fake = &fakeLoopHarness{env: e, milestone: "M-1"}
	loopFakes.Store(rt.Environ[0][len("RALPH_PROJECT__NAME="):], e.fake)
	t.Cleanup(func() { loopFakes.Delete(rt.Environ[0][len("RALPH_PROJECT__NAME="):]) })

	e.mustRun("initiative", "create", "Plan")
	e.mustRun("milestone", "create", "I-1", "Work")
	for i := 1; i <= tasks; i++ {
		e.addTask("M-1", fmt.Sprintf("task %d", i))
	}
	return e
}

// addTask creates a TODO task and returns its ID.
func (e *loopEnv) addTask(milestone, title string) string {
	e.t.Helper()
	var v service.TaskView
	e.mustJSON(&v, "task", "create", milestone, title, "--description", "do it", "--criteria", "it is done")
	e.mustRun("task", "status", v.ID, "TODO")
	return v.ID
}

func (e *loopEnv) loop(args ...string) (string, error) {
	e.t.Helper()
	return e.run(append([]string{"loop"}, args...)...)
}

func (e *loopEnv) tasks() []service.TaskView {
	e.t.Helper()
	var v []service.TaskView
	e.mustJSON(&v, "task", "list")
	return v
}

func (e *loopEnv) git(args ...string) string {
	e.t.Helper()
	return gitIn(e.t, e.rt.WorkDir, args...)
}

func (e *loopEnv) milestone(id string) service.MilestoneView {
	e.t.Helper()
	var v service.MilestoneView
	e.mustJSON(&v, "milestone", "show", id)
	return v
}

func (e *loopEnv) plan(milestone string) loop.Plan {
	e.t.Helper()
	out, err := e.loop("--milestone", milestone, "--dry-run", "--json")
	if err != nil {
		e.t.Fatalf("dry run: %v", err)
	}
	var p loop.Plan
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		e.t.Fatalf("plan JSON %q: %v", out, err)
	}
	return p
}

// advanceRemote adds a commit to the remote's main from a second clone and
// returns its hash.
func (e *loopEnv) advanceRemote() string {
	e.t.Helper()
	clone := filepath.Join(e.t.TempDir(), "clone")
	gitIn(e.t, e.t.TempDir(), "clone", "-q", e.remote, clone)
	gitIn(e.t, clone, "config", "user.name", "Other")
	gitIn(e.t, clone, "config", "user.email", "other@example.com")
	gitIn(e.t, clone, "commit", "-q", "--allow-empty", "-m", "upstream")
	gitIn(e.t, clone, "push", "-q", "origin", "main")
	return gitIn(e.t, clone, "rev-parse", "HEAD")
}

func (e *loopEnv) setEnv(kv string) { e.rt.Environ = append(e.rt.Environ, kv) }

func (e *loopEnv) runsDir() string {
	return filepath.Join(e.rt.WorkDir, names.ProjectDir, "runs")
}

func (e *loopEnv) assertClean() {
	e.t.Helper()
	repo, err := git.Open(context.Background(), e.rt.WorkDir)
	if err != nil {
		e.t.Fatal(err)
	}
	dirty, err := repo.Dirty(context.Background())
	if err != nil || len(dirty) > 0 {
		e.t.Errorf("work tree dirty = %v, %v", dirty, err)
	}
	if b := e.git("branch", "--show-current"); b != "main" {
		e.t.Errorf("checked-out branch = %q, want main", b)
	}
}

func TestLoopDryRun(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 2)
	before := e.mustRun("task", "list", "--json")

	out, err := e.loop("--milestone", "M-1", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "milestone:", "M-1", "Work", "initiative:", "I-1", "Plan",
		"branch:", "(from main)", "harness:", "claude_code", "model",
		"command:", "fake-agent --print  < prompt on stdin",
		"policy:", "max ", "iterations", "stall after", "commit per task", "commit trailer",
		"task 1", "task 2", "TODO")
	if strings.Contains(out, "first iteration prompt") {
		t.Errorf("prompt shown without --show-prompt:\n%s", out)
	}
	if e.fake.calls.Load() != 0 {
		t.Error("a session ran")
	}
	e.assertClean()
	if _, err := os.Stat(e.runsDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("runs directory: %v", err)
	}
	if after := e.mustRun("task", "list", "--json"); after != before {
		t.Errorf("statuses changed:\n%s\n%s", before, after)
	}

	plan := e.plan("M-1")
	if len(plan.Tasks) != 2 || plan.Milestone.ID != "M-1" {
		t.Errorf("plan = %+v", plan)
	}

	out, err = e.loop("--milestone", "M-1", "--dry-run", "--show-prompt")
	if err != nil {
		t.Fatal(err)
	}
	prompt := out[strings.Index(out, "first iteration prompt"):]
	mustContain(t, prompt, "task 1")

	e.mustRun("milestone", "create", "I-1", "Empty")
	out, err = e.loop("--milestone", "M-2", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, out, "nothing to loop: no IN_PROGRESS or TODO tasks")
	if e.fake.calls.Load() != 0 {
		t.Error("a session ran")
	}
}

func TestLoopRuns(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 2)
	base := e.git("rev-parse", "main")
	branch := e.plan("M-1").Branch

	out, err := e.loop("--milestone", "M-1")
	if err != nil {
		t.Fatalf("loop: %v\n%s", err, e.errOut)
	}
	mustContain(t, out, "M-1: completed after 2 iteration(s); 2 done, 2 commit(s), 0 blocked, 0 proposed, $0.50")
	mustContain(t, e.errOut.String(), "▶ [1/", "T-1 task 1", "✓ T-2 DONE")
	if strings.Contains(out, "▶") {
		t.Errorf("the feed reached stdout:\n%s", out)
	}
	if m := e.milestone("M-1"); m.Status != "DONE" || m.Branch != branch || m.BaseCommit != base {
		t.Errorf("milestone = %+v", m)
	}
	hashes := strings.Fields(e.git("rev-list", "--reverse", "main.."+branch))
	if len(hashes) != 2 {
		t.Fatalf("commits = %v", hashes)
	}
	tasks := e.tasks()
	for i, h := range hashes {
		id := fmt.Sprintf("T-%d", i+1)
		if subject := e.git("show", "-s", "--format=%s", h); subject != fmt.Sprintf("%s: task %d", id, i+1) {
			t.Errorf("subject = %q", subject)
		}
		mustContain(t, e.git("show", "-s", "--format=%B", h), "Ralph-Task: "+id)
		if tasks[i].Status != "DONE" || tasks[i].Commit != h {
			t.Errorf("task %d = %+v, want commit %s", i+1, tasks[i], h)
		}
	}
	if head := e.milestone("M-1").HeadCommit; head != hashes[1] {
		t.Errorf("head commit = %s, want %s", head, hashes[1])
	}
	e.assertClean()

	entries, err := os.ReadDir(filepath.Join(e.runsDir(), "M-1"))
	if err != nil {
		t.Fatal(err)
	}
	var prompts, transcripts int
	for _, en := range entries {
		switch {
		case strings.HasSuffix(en.Name(), ".prompt.md"):
			prompts++
		case strings.HasSuffix(en.Name(), ".jsonl"):
			transcripts++
		}
	}
	if prompts != 2 || transcripts != 2 {
		t.Errorf("runs/M-1 holds %d prompts and %d transcripts", prompts, transcripts)
	}

	t.Run("json", func(t *testing.T) {
		t.Parallel()
		e := newLoopEnv(t, 1)
		out, err := e.loop("--milestone", "M-1", "--json")
		if err != nil {
			t.Fatal(err)
		}
		var o loop.Outcome
		if err := json.Unmarshal([]byte(out), &o); err != nil {
			t.Fatalf("outcome %q: %v", out, err)
		}
		if o.StopReason != loop.StopCompleted || o.Iterations != 1 || len(o.Commits) != 1 {
			t.Errorf("outcome = %+v", o)
		}
	})
}

func TestLoopNeedsHuman(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 3)
	e.fake.behave = func(ctx context.Context, taskID string) (harness.Result, error) {
		var err error
		if taskID == "T-2" {
			err = e.fake.exec(ctx, nil, "task", "status", taskID, "BLOCKED", "--reason", "stuck")
		} else {
			err = e.fake.finish(ctx, taskID)
		}
		return harness.Result{Completed: true, Subtype: "success", Turns: 1}, err
	}
	out, err := e.loop("--milestone", "M-1")
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v", err)
	}
	if e.fake.calls.Load() != 3 {
		t.Errorf("sessions = %d, want 3", e.fake.calls.Load())
	}
	mustContain(t, out, "M-1: needs_human after 3 iteration(s); 2 done, 2 commit(s), 1 blocked, 0 proposed")
}

func TestLoopRefusesUnmetDependency(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 1)
	e.mustRun("milestone", "create", "I-1", "Second", "--depends-on", "M-1")
	e.addTask("M-2", "later")
	e.fake.milestone = "M-2"

	_, err := e.loop("--milestone", "M-2")
	if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "M-1") {
		t.Fatalf("err = %v", err)
	}
	if e.fake.calls.Load() != 0 {
		t.Error("a session ran")
	}

	if _, err := e.loop("--milestone", "M-2", "--dry-run"); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	mustContain(t, e.errOut.String(), "M-2 depends on M-1")

	if _, err := e.loop("--milestone", "M-2", "--force"); err != nil {
		t.Fatalf("--force: %v\n%s", err, e.errOut)
	}
	if e.fake.calls.Load() != 1 {
		t.Errorf("sessions = %d, want 1", e.fake.calls.Load())
	}
}

func TestLoopStaleBase(t *testing.T) {
	t.Parallel()
	t.Run("refuse", func(t *testing.T) {
		t.Parallel()
		e := newLoopEnv(t, 1)
		e.advanceRemote()
		_, err := e.loop("--milestone", "M-1")
		if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "sync") {
			t.Fatalf("err = %v", err)
		}
		if e.fake.calls.Load() != 0 {
			t.Error("a session ran")
		}
		if _, err := e.loop("--milestone", "M-1", "--dry-run"); err != nil {
			t.Fatalf("dry run: %v", err)
		}
		mustContain(t, e.errOut.String(), "would refuse")
	})
	t.Run("sync", func(t *testing.T) {
		t.Parallel()
		e := newLoopEnv(t, 1)
		tip := e.advanceRemote()
		e.setEnv("RALPH_GIT__STALE_BASE=sync")
		if _, err := e.loop("--milestone", "M-1"); err != nil {
			t.Fatalf("loop: %v\n%s", err, e.errOut)
		}
		mustContain(t, e.errOut.String(), "fast-forwarded main")
		if got := e.git("rev-parse", "main"); got != tip {
			t.Errorf("main = %s, want %s", got, tip)
		}
		if e.fake.calls.Load() != 1 {
			t.Errorf("sessions = %d, want 1", e.fake.calls.Load())
		}
	})
	t.Run("force", func(t *testing.T) {
		t.Parallel()
		e := newLoopEnv(t, 1)
		tip := e.advanceRemote()
		if _, err := e.loop("--milestone", "M-1", "--force"); err != nil {
			t.Fatalf("loop: %v\n%s", err, e.errOut)
		}
		if got := e.git("rev-parse", "main"); got == tip {
			t.Error("--force synced the base")
		}
		if e.fake.calls.Load() != 1 {
			t.Errorf("sessions = %d, want 1", e.fake.calls.Load())
		}
	})
}

func TestLoopNeedsGitRepository(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("initiative", "create", "Plan")
	e.mustRun("milestone", "create", "I-1", "Work")
	_, err := e.run("loop", "--milestone", "M-1")
	if err == nil || errors.Is(err, errs.ErrNeedsHuman) || !errors.Is(err, git.ErrNotGitRepo) {
		t.Fatalf("err = %v", err)
	}
	mustContain(t, err.Error(), "the loop needs a git repository")
}

func TestLoopBypassPermissionsWarning(t *testing.T) {
	t.Parallel()
	const warning = "the agent can run anything unprompted; use only in a sandbox"
	for _, tt := range []struct {
		mode string
		want bool
	}{{"acceptEdits", false}, {"bypassPermissions", true}} {
		t.Run(tt.mode, func(t *testing.T) {
			t.Parallel()
			e := newLoopEnv(t, 1)
			e.setEnv("RALPH_HARNESS__CLAUDE_CODE__PERMISSION_MODE=" + tt.mode)
			if _, err := e.loop("--milestone", "M-1"); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(e.errOut.String(), warning); got != tt.want {
				t.Errorf("warning shown = %v, want %v\n%s", got, tt.want, e.errOut)
			}
		})
	}
}

func TestLoopInterrupted(t *testing.T) {
	t.Parallel()
	e := newLoopEnv(t, 2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.fake.behave = func(ctx context.Context, _ string) (harness.Result, error) {
		cancel()
		return harness.Result{}, ctx.Err()
	}
	err := Execute(ctx, e.rt, []string{"loop", "--milestone", "M-1"})
	if !errors.Is(err, errs.ErrInterrupted) {
		t.Fatalf("err = %v", err)
	}
	if got := e.tasks()[0].Status; got != "IN_PROGRESS" {
		t.Errorf("T-1 = %s, want IN_PROGRESS", got)
	}
}

func TestLoopFlags(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	if _, err := e.run("loop"); err == nil || !strings.Contains(err.Error(), "milestone") {
		t.Errorf("without --milestone: err = %v", err)
	}
	_, err := e.run("loop", "--milestone", "T-1")
	if err == nil {
		t.Fatal("T-1 accepted as a milestone")
	}
	mustContain(t, err.Error(), "T-1", "milestone")
}
