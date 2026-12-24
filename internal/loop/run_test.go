package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/executor"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/looplock"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

type sessionFunc func(ctx context.Context, call int, s executor.Session) (harness.Result, error)

type fakeWorkspace struct {
	repo    git.Repo
	session sessionFunc
	calls   int
	prompts []string
	closed  int
}

func (w *fakeWorkspace) Repo() git.Repo { return w.repo }

func (w *fakeWorkspace) RunSession(ctx context.Context, s executor.Session) (harness.Result, error) {
	w.calls++
	w.prompts = append(w.prompts, s.Prompt)
	return w.session(ctx, w.calls, s)
}

func (w *fakeWorkspace) Close() error {
	w.closed++
	return nil
}

type fakeExecutor struct {
	ws      *fakeWorkspace
	openErr error
}

func (e fakeExecutor) Open(context.Context) (executor.Workspace, error) {
	if e.openErr != nil {
		return nil, e.openErr
	}
	return e.ws, nil
}

var okResult = harness.Result{Completed: true, Subtype: "success", Turns: 1, CostUSD: 0.25}

var fixedNow = time.Date(2026, 12, 19, 10, 11, 12, 0, time.UTC)

type runEnv struct {
	*branchEnv
	ws      *fakeWorkspace
	openErr error
}

// newRunEnv creates a repository on main, a service whose stall threshold
// follows the configuration after mutate, and a workspace over the repository.
func newRunEnv(t *testing.T, mutate func(*config.Config)) *runEnv {
	t.Helper()
	b := newBranchEnv(t)
	b.repo.Exclude = names.ProjectDir
	b.cfg.Git.CommitTrailer = true
	if mutate != nil {
		mutate(b.cfg)
	}
	p, err := store.EnsureImplicitProject(t.Context(), b.st, "Demo")
	if err != nil {
		t.Fatal(err)
	}
	svc, err := service.New(b.st, service.Options{ProjectID: p.Project.ID, StallThreshold: b.cfg.Loop.StallThreshold})
	if err != nil {
		t.Fatal(err)
	}
	b.svc = svc
	return &runEnv{branchEnv: b, ws: &fakeWorkspace{repo: b.repo}}
}

func (e *runEnv) runner() Runner {
	return Runner{
		Service:    e.svc,
		Claims:     application.NewLockFile(e.dir, e.cfg),
		Config:     e.cfg,
		ProjectDir: e.dir,
		Executor:   fakeExecutor{ws: e.ws, openErr: e.openErr},
		Out:        &e.out,
		Now:        func() time.Time { return fixedNow },
	}
}

func (e *runEnv) run(t *testing.T, ctx context.Context, session sessionFunc) (Outcome, error) {
	t.Helper()
	e.ws.session = session
	plan, err := e.planner().Plan(ctx, e.mID)
	if err != nil {
		t.Fatal(err)
	}
	return e.runner().Run(ctx, plan)
}

// current returns the task the loop is working on.
func (e *runEnv) current(t *testing.T) (int64, string) {
	t.Helper()
	next, err := e.svc.NextTask(t.Context(), e.mID)
	if err != nil || next == nil {
		t.Fatalf("NextTask = %v, %v", next, err)
	}
	return mustTaskID(t, *next), next.ID
}

func (e *runEnv) setCurrent(t *testing.T, to domain.Status, reason string) {
	t.Helper()
	id, _ := e.current(t)
	if _, err := e.svc.SetTaskStatus(t.Context(), id, to, reason); err != nil {
		t.Fatal(err)
	}
}

func (e *runEnv) get(t *testing.T, id int64) service.TaskView {
	t.Helper()
	tv, err := e.svc.GetTask(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return tv
}

func (e *runEnv) writeFile(t *testing.T, name string) {
	t.Helper()
	e.write(t, name, name+"\n")
}

// finishWithFile writes a file named after the call and sets the current task DONE.
func (e *runEnv) finishWithFile(t *testing.T, call int) {
	t.Helper()
	e.writeFile(t, fmt.Sprintf("work-%d.txt", call))
	e.setCurrent(t, domain.StatusDone, "finished")
}

func doneSession(e *runEnv, t *testing.T) sessionFunc {
	return func(_ context.Context, call int, _ executor.Session) (harness.Result, error) {
		e.finishWithFile(t, call)
		return okResult, nil
	}
}

func (e *runEnv) wantOnStart(t *testing.T) {
	t.Helper()
	if cur := currentBranch(t, e.dir); cur != "main" {
		t.Errorf("branch = %q, want main", cur)
	}
}

func taskName(id int64) string { return domain.FormatID(domain.KindTask, id) }

func TestRunCompletesMilestone(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	a := e.task(t, "alpha", 1, domain.StatusTodo)
	b := e.task(t, "beta", 2, domain.StatusTodo)

	out, err := e.run(t, t.Context(), doneSession(e, t))
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, e.out.String())
	}
	if out.StopReason != StopCompleted || out.Iterations != 2 {
		t.Errorf("stop = %q after %d iterations", out.StopReason, out.Iterations)
	}
	if want := []string{taskName(a), taskName(b)}; strings.Join(out.Done, ",") != strings.Join(want, ",") {
		t.Errorf("Done = %v, want %v", out.Done, want)
	}
	if len(out.Commits) != 2 {
		t.Fatalf("Commits = %v", out.Commits)
	}
	if n := gitCmd(t, e.dir, "rev-list", "--count", "main.."+testMilestoneBranch); n != "2" {
		t.Errorf("commits on the milestone branch = %s", n)
	}
	log := gitCmd(t, e.dir, "log", "--format=%B", "main.."+testMilestoneBranch)
	for _, id := range out.Done {
		if !strings.Contains(log, "Ralph-Task: "+id) {
			t.Errorf("log lacks the trailer for %s:\n%s", id, log)
		}
	}
	for i, id := range []int64{a, b} {
		if got := e.get(t, id).Commit; got != out.Commits[i] {
			t.Errorf("recorded commit of %s = %q, want %q", taskName(id), got, out.Commits[i])
		}
	}
	m, err := e.svc.GetMilestone(t.Context(), e.mID)
	if err != nil || m.Status != domain.MilestoneDone {
		t.Errorf("milestone = %v, %v", m.Status, err)
	}
	e.wantOnStart(t)
	if len(e.ws.prompts) != 2 || e.ws.prompts[0] == e.ws.prompts[1] {
		t.Fatalf("prompts = %q", e.ws.prompts)
	}
	for i, p := range e.ws.prompts {
		own, other := []string{"alpha", "beta"}[i], []string{"beta", "alpha"}[i]
		if !strings.Contains(p, own) || strings.Contains(p, other) {
			t.Errorf("prompt %d does not name only %s:\n%s", i+1, own, p)
		}
	}
	if out.CostUSD != 0.5 {
		t.Errorf("cost = %v", out.CostUSD)
	}
	if want := "next: " + names.Binary + " pr create --milestone M-1"; !strings.Contains(e.out.String(), want) {
		t.Errorf("feed lacks %q:\n%s", want, e.out.String())
	}
	if e.ws.closed != 1 {
		t.Errorf("workspace closed %d times", e.ws.closed)
	}
}

func TestRunSkipsBlockedAndStopsForHuman(t *testing.T) {
	t.Parallel()
	for _, status := range []domain.Status{domain.StatusBlocked, domain.StatusProposed} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			e := newRunEnv(t, nil)
			e.task(t, "first", 1, domain.StatusTodo)
			held := e.task(t, "held", 2, status)
			e.task(t, "last", 3, domain.StatusTodo)

			out, err := e.run(t, t.Context(), doneSession(e, t))
			if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), taskName(held)) {
				t.Fatalf("err = %v, want ErrNeedsHuman naming %s", err, taskName(held))
			}
			if out.StopReason != StopNeedsHuman || len(out.Done) != 2 {
				t.Errorf("stop = %q, done = %v", out.StopReason, out.Done)
			}
			wantBlocked, wantProposed := []string{taskName(held)}, []string{}
			if status == domain.StatusProposed {
				wantBlocked, wantProposed = wantProposed, wantBlocked
			}
			if fmt.Sprint(out.Blocked) != fmt.Sprint(wantBlocked) || fmt.Sprint(out.Proposed) != fmt.Sprint(wantProposed) {
				t.Errorf("blocked = %v, proposed = %v", out.Blocked, out.Proposed)
			}
			if got := e.get(t, held).Status; got != string(status) {
				t.Errorf("held task = %s", got)
			}
			e.wantOnStart(t)
		})
	}
}

func TestRunAgentKickbacks(t *testing.T) {
	t.Parallel()
	for _, status := range []domain.Status{domain.StatusBlocked, domain.StatusProposed} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			e := newRunEnv(t, nil)
			id := e.task(t, "tricky", 1, domain.StatusTodo)
			out, err := e.run(t, t.Context(), func(context.Context, int, executor.Session) (harness.Result, error) {
				e.setCurrent(t, status, "needs a person")
				return okResult, nil
			})
			if !errors.Is(err, errs.ErrNeedsHuman) || out.StopReason != StopNeedsHuman || out.Iterations != 1 {
				t.Fatalf("stop = %q after %d iterations, err = %v", out.StopReason, out.Iterations, err)
			}
			if tv := e.get(t, id); tv.Status != string(status) || tv.FailureCount != 0 {
				t.Errorf("task = %s with %d failures", tv.Status, tv.FailureCount)
			}
		})
	}
}

func TestRunIterationLimit(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, func(c *config.Config) { c.Loop.MaxIterations = 1 })
	e.task(t, "one", 1, domain.StatusTodo)
	second := e.task(t, "two", 2, domain.StatusTodo)

	out, err := e.run(t, t.Context(), doneSession(e, t))
	if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "loop.max_iterations") {
		t.Fatalf("err = %v", err)
	}
	if out.StopReason != StopIterationLimit || out.Iterations != 1 || len(out.Done) != 1 {
		t.Errorf("stop = %q, iterations = %d, done = %v", out.StopReason, out.Iterations, out.Done)
	}
	if got := e.get(t, second).Status; got != string(domain.StatusTodo) {
		t.Errorf("second task = %s", got)
	}
	e.wantOnStart(t)
}

func TestRunDirtyTree(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	e.task(t, "one", 1, domain.StatusTodo)
	e.writeFile(t, "stray.txt")

	out, err := e.run(t, t.Context(), doneSession(e, t))
	if !errors.Is(err, errs.ErrNeedsHuman) || out.StopReason != StopNeedsHuman {
		t.Fatalf("stop = %q, err = %v", out.StopReason, err)
	}
	if e.ws.calls != 0 {
		t.Errorf("%d sessions ran", e.ws.calls)
	}
	if e.ws.closed != 1 {
		t.Errorf("workspace closed %d times", e.ws.closed)
	}
}

func TestRunResumesInProgressTask(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	first := e.task(t, "first", 1, domain.StatusTodo)
	resumed := e.task(t, "resumed", 2, domain.StatusInProgress)

	var seen []string
	out, err := e.run(t, t.Context(), func(_ context.Context, call int, _ executor.Session) (harness.Result, error) {
		_, id := e.current(t)
		seen = append(seen, id)
		e.finishWithFile(t, call)
		return okResult, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{taskName(resumed), taskName(first)}; fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Errorf("order = %v, want %v", seen, want)
	}
	if out.StopReason != StopCompleted {
		t.Errorf("stop = %q", out.StopReason)
	}
	for _, n := range e.get(t, resumed).Notes {
		if strings.Contains(n.Body, "loop iteration") {
			t.Errorf("resumed task was set IN_PROGRESS again: %q", n.Body)
		}
	}
}

func TestRunInterruptedLeavesTaskInProgress(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	id := e.task(t, "long", 1, domain.StatusTodo)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	out, err := e.run(t, ctx, func(ctx context.Context, _ int, _ executor.Session) (harness.Result, error) {
		cancel()
		return harness.Result{}, ctx.Err()
	})
	if !errors.Is(err, context.Canceled) || out.StopReason != StopInterrupted {
		t.Fatalf("stop = %q, err = %v", out.StopReason, err)
	}
	if tv := e.get(t, id); tv.Status != string(domain.StatusInProgress) || tv.FailureCount != 0 {
		t.Errorf("task = %s with %d failures", tv.Status, tv.FailureCount)
	}
	e.wantOnStart(t)
}

func TestRunToolsUnavailableCountsNoFailure(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	id := e.task(t, "blind", 1, domain.StatusTodo)

	out, err := e.run(t, t.Context(), func(context.Context, int, executor.Session) (harness.Result, error) {
		return harness.Result{}, harness.ErrToolsUnavailable
	})
	if !errors.Is(err, harness.ErrToolsUnavailable) || out.StopReason != StopError {
		t.Fatalf("stop = %q, err = %v", out.StopReason, err)
	}
	if tv := e.get(t, id); tv.Status != string(domain.StatusInProgress) || tv.FailureCount != 0 {
		t.Errorf("task = %s with %d failures", tv.Status, tv.FailureCount)
	}
	e.wantOnStart(t)
}

func TestRunSessionErrorCountsFailureAndContinues(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	id := e.task(t, "flaky", 1, domain.StatusTodo)

	out, err := e.run(t, t.Context(), func(_ context.Context, call int, _ executor.Session) (harness.Result, error) {
		if call == 1 {
			return harness.Result{}, errors.New("the process would not start")
		}
		e.finishWithFile(t, call)
		return okResult, nil
	})
	if err != nil || out.StopReason != StopCompleted || out.Iterations != 2 {
		t.Fatalf("stop = %q after %d iterations, err = %v", out.StopReason, out.Iterations, err)
	}
	var found bool
	for _, n := range e.get(t, id).Notes {
		found = found || strings.Contains(n.Body, "the process would not start")
	}
	if !found {
		t.Error("the session error was not recorded as the reason")
	}
}

func TestRunSessionFailureReasonIsStorableText(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	id := e.task(t, "flaky", 1, domain.StatusTodo)

	out, err := e.run(t, t.Context(), func(_ context.Context, call int, _ executor.Session) (harness.Result, error) {
		if call == 1 {
			return harness.Result{Summary: "bad \x00gateway \xff"}, nil
		}
		e.finishWithFile(t, call)
		return okResult, nil
	})
	if err != nil || out.StopReason != StopCompleted {
		t.Fatalf("stop = %q, err = %v", out.StopReason, err)
	}
	var found bool
	for _, n := range e.get(t, id).Notes {
		found = found || strings.HasSuffix(n.Body, ": bad gateway \uFFFD")
	}
	if !found {
		t.Errorf("notes = %+v, want the reason cleaned", e.get(t, id).Notes)
	}
}

func TestRunLockContention(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	e.task(t, "one", 1, domain.StatusTodo)
	path := config.LoopLockPath(e.dir, e.cfg)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	held, err := looplock.Acquire(path, "milestone M-9")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()

	_, err = e.run(t, t.Context(), doneSession(e, t))
	if !errors.Is(err, looplock.ErrLoopRunning) {
		t.Fatalf("err = %v", err)
	}
	if e.ws.calls != 0 || e.ws.closed != 0 {
		t.Errorf("calls = %d, closed = %d", e.ws.calls, e.ws.closed)
	}
}

func TestRunSharedLockNamesCheckout(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(dir, "shared.db")
	e := newRunEnv(t, func(c *config.Config) { c.Storage.Path = db })
	e.task(t, "one", 1, domain.StatusTodo)

	var holder looplock.Holder
	var held bool
	_, err = e.run(t, t.Context(), func(_ context.Context, call int, _ executor.Session) (harness.Result, error) {
		var err error
		if holder, held, err = looplock.Probe(db + ".loop.lock"); err != nil {
			t.Error(err)
		}
		e.finishWithFile(t, call)
		return okResult, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !held {
		t.Skip("locking is a no-op on this platform")
	}
	if holder.Checkout != e.dir {
		t.Errorf("holder = %+v, want checkout %s", holder, e.dir)
	}
}

func TestRunReturnsToStartOnEveryExit(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		mutate  func(*config.Config)
		session func(e *runEnv, t *testing.T) sessionFunc
	}{
		"completed": {session: doneSession},
		"limit": {
			mutate:  func(c *config.Config) { c.Loop.MaxIterations = 1 },
			session: func(e *runEnv, t *testing.T) sessionFunc { return doneSession(e, t) },
		},
		"tools": {session: func(*runEnv, *testing.T) sessionFunc {
			return func(context.Context, int, executor.Session) (harness.Result, error) {
				return harness.Result{}, harness.ErrToolsUnavailable
			}
		}},
		"kickback": {session: func(e *runEnv, t *testing.T) sessionFunc {
			return func(context.Context, int, executor.Session) (harness.Result, error) {
				e.setCurrent(t, domain.StatusBlocked, "stuck")
				return okResult, nil
			}
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newRunEnv(t, c.mutate)
			e.task(t, "one", 1, domain.StatusTodo)
			e.task(t, "two", 2, domain.StatusTodo)
			if _, err := e.run(t, t.Context(), c.session(e, t)); name == "completed" && err != nil {
				t.Fatal(err)
			}
			e.wantOnStart(t)
		})
	}
}

func TestRunExecutorOpenError(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	e.task(t, "one", 1, domain.StatusTodo)
	e.openErr = fmt.Errorf("%s: %w", e.dir, git.ErrNotGitRepo)

	out, err := e.run(t, t.Context(), doneSession(e, t))
	if err == nil || !strings.Contains(err.Error(), "the loop needs a git repository") || !errors.Is(err, git.ErrNotGitRepo) {
		t.Fatalf("err = %v", err)
	}
	if out.StopReason != StopError {
		t.Errorf("stop = %q", out.StopReason)
	}
}

func TestRunStallBlocksTask(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, func(c *config.Config) { c.Loop.StallThreshold = 3 })
	id := e.task(t, "stuck", 1, domain.StatusTodo)

	var failures []int
	out, err := e.run(t, t.Context(), func(context.Context, int, executor.Session) (harness.Result, error) {
		failures = append(failures, e.get(t, id).FailureCount)
		return okResult, nil
	})
	if !errors.Is(err, errs.ErrNeedsHuman) || out.StopReason != StopNeedsHuman {
		t.Fatalf("stop = %q, err = %v", out.StopReason, err)
	}
	if fmt.Sprint(failures) != "[0 1 2]" || out.Iterations != 3 {
		t.Errorf("failure counts at session start = %v after %d iterations", failures, out.Iterations)
	}
	tv := e.get(t, id)
	if tv.Status != string(domain.StatusBlocked) || tv.FailureCount != 3 {
		t.Errorf("task = %s with %d failures", tv.Status, tv.FailureCount)
	}
	if fmt.Sprint(out.Blocked) != "["+taskName(id)+"]" {
		t.Errorf("Blocked = %v", out.Blocked)
	}
	var reason bool
	for _, n := range tv.Notes {
		reason = reason || strings.Contains(n.Body, "the session ended without setting a status")
	}
	if !reason {
		t.Errorf("notes lack the session reason: %+v", tv.Notes)
	}
}

func TestRunWritesPromptAndTranscript(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	e.task(t, "logged", 1, domain.StatusTodo)
	lines := "{\"type\":\"system\"}\n{\"type\":\"result\"}\n"

	out, err := e.run(t, t.Context(), func(_ context.Context, call int, s executor.Session) (harness.Result, error) {
		for _, l := range strings.SplitAfter(lines, "\n") {
			if _, err := s.Transcript.Write([]byte(l)); err != nil {
				t.Error(err)
			}
		}
		e.finishWithFile(t, call)
		return okResult, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.dir, names.ProjectDir, "runs", "M-1")
	base := filepath.Join(dir, "20261219-101112-01-T-1")
	want := []string{base + ".prompt.md", base + ".jsonl"}
	if fmt.Sprint(out.Logs) != fmt.Sprint(want) {
		t.Fatalf("Logs = %v, want %v", out.Logs, want)
	}
	if got, err := os.ReadFile(want[0]); err != nil || string(got) != e.ws.prompts[0] {
		t.Errorf("prompt file = %q, %v", got, err)
	}
	if got, err := os.ReadFile(want[1]); err != nil || string(got) != lines {
		t.Errorf("transcript = %q, %v", got, err)
	}
}

func TestRunUnwritableRunsDirectoryIsReported(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	e.task(t, "unlogged", 1, domain.StatusTodo)
	projectDir := filepath.Join(e.dir, names.ProjectDir)
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "runs"), []byte("in the way"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := e.run(t, t.Context(), func(_ context.Context, call int, s executor.Session) (harness.Result, error) {
		if s.Transcript != nil {
			t.Error("a transcript was offered although none could be created")
		}
		e.finishWithFile(t, call)
		return okResult, nil
	})
	if err != nil || out.StopReason != StopCompleted {
		t.Fatalf("stop = %q, err = %v", out.StopReason, err)
	}
	if len(out.Logs) != 0 {
		t.Errorf("Logs = %v", out.Logs)
	}
	if !strings.Contains(e.out.String(), "could not create") {
		t.Errorf("feed:\n%s", e.out.String())
	}
}

func TestRunStashesLeftoverBeforeNextTask(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	first := e.task(t, "first", 1, domain.StatusTodo)
	e.task(t, "second", 2, domain.StatusTodo)

	var cleanForSecond bool
	out, err := e.run(t, t.Context(), func(_ context.Context, call int, _ executor.Session) (harness.Result, error) {
		if call == 1 {
			e.writeFile(t, "partial.txt")
			e.setCurrent(t, domain.StatusBlocked, "cannot go on")
			return okResult, nil
		}
		_, statErr := os.Stat(filepath.Join(e.dir, "partial.txt"))
		cleanForSecond = errors.Is(statErr, os.ErrNotExist)
		e.finishWithFile(t, call)
		return okResult, nil
	})
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v", err)
	}
	if !cleanForSecond {
		t.Error("the second task started with the first one's changes in the tree")
	}
	want := names.Binary + ": unfinished work on " + taskName(first) + " (M-1)"
	if fmt.Sprint(out.Stashes) != "["+want+"]" {
		t.Errorf("Stashes = %v", out.Stashes)
	}
	if list := gitCmd(t, e.dir, "stash", "list"); !strings.Contains(list, want) {
		t.Errorf("stash list = %q", list)
	}
}

func TestRunKeepsWorkForRetryOfSameTask(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	e.task(t, "retried", 1, domain.StatusTodo)

	var kept bool
	out, err := e.run(t, t.Context(), func(_ context.Context, call int, _ executor.Session) (harness.Result, error) {
		if call == 1 {
			e.writeFile(t, "partial.txt")
			return okResult, nil
		}
		_, statErr := os.Stat(filepath.Join(e.dir, "partial.txt"))
		kept = statErr == nil
		e.finishWithFile(t, call)
		return okResult, nil
	})
	if err != nil || out.StopReason != StopCompleted {
		t.Fatalf("stop = %q, err = %v", out.StopReason, err)
	}
	if !kept || len(out.Stashes) != 0 {
		t.Errorf("kept = %v, stashes = %v", kept, out.Stashes)
	}
	if files := gitCmd(t, e.dir, "show", "--name-only", "--format=", testMilestoneBranch); !strings.Contains(files, "partial.txt") {
		t.Errorf("the commit lacks the first attempt's file:\n%s", files)
	}
}

func TestRunRecordsHeadForUnfinishedIterations(t *testing.T) {
	t.Parallel()
	e := newRunEnv(t, nil)
	e.task(t, "slow", 1, domain.StatusTodo)

	out, err := e.run(t, t.Context(), func(_ context.Context, call int, _ executor.Session) (harness.Result, error) {
		commitFile(t, e.dir, fmt.Sprintf("agent-%d.txt", call))
		if call == 1 {
			return okResult, nil
		}
		return harness.Result{}, harness.ErrToolsUnavailable
	})
	if !errors.Is(err, harness.ErrToolsUnavailable) {
		t.Fatalf("err = %v", err)
	}
	tip := gitCmd(t, e.dir, "rev-parse", out.Branch)
	e.wantRecord(t, out.Branch, gitCmd(t, e.dir, "rev-parse", "main"), tip)
}

func TestOutcomeJSONArraysAreNeverNull(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(newOutcome(Plan{}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "null") {
		t.Errorf("outcome = %s", b)
	}
	for _, key := range []string{"milestone", "branch", "stop_reason", "iterations", "done", "commits", "blocked", "proposed", "stashes", "logs", "cost_usd"} {
		if !strings.Contains(string(b), `"`+key+`"`) {
			t.Errorf("outcome lacks %q: %s", key, b)
		}
	}
}
