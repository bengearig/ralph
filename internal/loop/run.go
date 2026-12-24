package loop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/executor"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/remote"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// Stop reasons reported in an Outcome.
const (
	StopCompleted      = "completed"
	StopNeedsHuman     = "needs_human"
	StopIterationLimit = "iteration_limit"
	StopInterrupted    = "interrupted"
	StopError          = "error"
)

const reasonRunes = 300

// Runner executes loop plans, one fresh session per task.
type Runner struct {
	Service    application.Application
	Claims     application.Claims
	Config     *config.Config
	ProjectDir string
	Executor   executor.Executor
	// Out receives the progress feed; nil is silent.
	Out io.Writer
	// Now names the run logs; nil means time.Now.
	Now func() time.Time
}

// Outcome summarizes a loop run.
type Outcome struct {
	Milestone  string   `json:"milestone"`
	OneOff     bool     `json:"one_off,omitempty"`
	Branch     string   `json:"branch"`
	StopReason string   `json:"stop_reason"`
	Iterations int      `json:"iterations"`
	Done       []string `json:"done"`
	Commits    []string `json:"commits"`
	Blocked    []string `json:"blocked"`
	Proposed   []string `json:"proposed"`
	// Suggestions holds those made during this run, oldest first.
	Suggestions []Suggestion `json:"suggestions"`
	// Stashes holds the messages of the stashes that set aside unfinished
	// work before another task started.
	Stashes []string `json:"stashes"`
	// Logs lists the prompt and transcript files written.
	Logs    []string `json:"logs"`
	CostUSD float64  `json:"cost_usd"`
}

func newOutcome(plan Plan) Outcome {
	return Outcome{
		Milestone:   plan.Milestone.ID,
		OneOff:      plan.OneOff,
		Branch:      plan.Branch,
		StopReason:  StopError,
		Done:        []string{},
		Commits:     []string{},
		Blocked:     []string{},
		Proposed:    []string{},
		Suggestions: []Suggestion{},
		Stashes:     []string{},
		Logs:        []string{},
	}
}

// Run works the plan's milestone until nothing loopable remains or the
// iteration limit is reached. A stop that needs a person returns an error
// wrapping errs.ErrNeedsHuman. A session that cannot reach the tools or is
// interrupted leaves its task IN_PROGRESS so the next run resumes it.
func (r Runner) Run(ctx context.Context, plan Plan) (Outcome, error) {
	out := newOutcome(plan)
	f := feed{w: r.Out}

	milestoneID := plan.MilestoneID

	release, err := r.Claims.ClaimWork(ctx, service.Work{MilestoneID: milestoneID, DisplayID: plan.Milestone.ID, OneOff: plan.OneOff})
	if err != nil {
		if errors.Is(err, errs.ErrNeedsHuman) {
			out.StopReason = StopNeedsHuman
		}
		return out, err
	}
	defer func() {
		if err := release(context.WithoutCancel(ctx)); err != nil {
			f.printf("! releasing the claim: %v\n", err)
		}
	}()

	ws, err := r.Executor.Open(ctx)
	if err != nil {
		if errors.Is(err, git.ErrNotGitRepo) {
			err = fmt.Errorf("the loop needs a git repository: %w", err)
		}
		return out, err
	}
	defer func() {
		if err := ws.Close(); err != nil {
			f.printf("! closing the workspace: %v\n", err)
		}
	}()

	repo := ws.Repo()
	// Before anything moves the branches the results are about.
	box := newOutbox(r.Config, r.ProjectDir)
	if err := r.replay(ctx, box, repo, plan, f); err != nil {
		return out, stopped(ctx, &out, f, err)
	}
	if box != nil && len(plan.Tasks) == 0 {
		m, err := r.Service.GetMilestone(ctx, milestoneID)
		if err != nil {
			return out, err
		}
		// Planned only to report, so there is no branch to work.
		if m.Branch == "" || m.MergedAt != "" {
			return out, ErrNothingToLoop
		}
	}
	if start, ok := readStart(ctx, repo); ok {
		defer restoreStart(ctx, repo, start, plan.Branch, f)
	}

	br := branchRun{plan: plan, repo: repo, svc: r.Service, cfg: r.Config, feed: f, box: box}
	if err := prepareBranch(ctx, br); err != nil {
		if errors.Is(err, errs.ErrNeedsHuman) {
			out.StopReason = StopNeedsHuman
		}
		return out, err
	}
	if err := br.pushPending(ctx); err != nil {
		return out, stopped(ctx, &out, f, err)
	}

	now := r.Now
	if now == nil {
		now = time.Now
	}

	// previous is the unfinished task of the last iteration, whose changes
	// may still be in the work tree.
	var previous *service.TaskView
	limitHit := true
	for iter := 1; iter <= plan.MaxIterations; iter++ {
		if ctx.Err() != nil {
			return out, interrupted(ctx, &out, f, "")
		}
		next, err := r.Service.NextTask(ctx, milestoneID)
		if err != nil {
			return out, err
		}
		if next == nil {
			limitHit = false
			break
		}
		if previous != nil {
			msg, err := stashLeftover(ctx, br, *previous, *next)
			if err != nil {
				return out, err
			}
			if msg != "" {
				out.Stashes = append(out.Stashes, msg)
			}
		}
		taskID, err := domain.ParseID(domain.KindTask, next.ID)
		if err != nil {
			return out, err
		}
		if next.Status == string(domain.StatusTodo) {
			if _, err := r.Service.SetTaskStatus(ctx, taskID, domain.StatusInProgress, fmt.Sprintf("loop iteration %d", iter)); err != nil {
				return out, err
			}
		}
		task, err := r.Service.GetTask(ctx, taskID)
		if err != nil {
			return out, err
		}
		prompt, err := RenderPrompt(r.Config, r.ProjectDir, PromptData{
			Project:        plan.Project,
			Server:         names.MCPServerName,
			Initiative:     plan.Initiative,
			Milestone:      plan.Milestone,
			OneOff:         plan.OneOff,
			Branch:         plan.Branch,
			Iteration:      iter,
			MaxIterations:  plan.MaxIterations,
			StallThreshold: plan.StallThreshold,
			CommitPerTask:  plan.CommitPerTask,
			Task:           task,
		})
		if err != nil {
			return out, err
		}

		out.Iterations = iter
		f.printf("▶ [%d/%d] %s %s\n", iter, plan.MaxIterations, task.ID, task.Title)
		res, err := r.runSession(ctx, ws, plan, task, iter, prompt, now(), &out, f)
		out.CostUSD += res.CostUSD
		stats := fmt.Sprintf("%d turns · %s", res.Turns, FormatCost(res.CostUSD))
		r.collectSuggestions(ctx, taskID, task, &out, f)

		kept := box.entry(plan, task.ID)

		switch {
		case errors.Is(err, harness.ErrToolsUnavailable):
			_ = recordHead(ctx, br, kept)
			// An unreachable server keeps the session's tools from starting.
			if _, perr := r.Service.GetProject(ctx); perr != nil {
				err = fmt.Errorf("%w; %w", err, perr)
			}
			f.printf("■ %s left IN_PROGRESS: %v\n", task.ID, err)
			return out, err
		case ctx.Err() != nil:
			_ = recordHead(ctx, br, kept)
			return out, interrupted(ctx, &out, f, task.ID+" left IN_PROGRESS, ")
		}

		after, read, err2 := r.finishSession(ctx, taskID, res, err)
		if err2 != nil {
			if !read && !errors.Is(err2, store.ErrNotFound) {
				br.keepUnread(ctx, kept)
			}
			_ = recordHead(ctx, br, kept)
			return out, br.unsent(err2, kept)
		}
		previous = nil
		committed := false
		if after.Status != string(domain.StatusDone) {
			previous = &after
		}
		switch domain.Status(after.Status) {
		case domain.StatusDone:
			f.printf("✓ %s DONE · %s\n", after.ID, stats)
			out.Done = append(out.Done, after.ID)
			hash, err := commitTask(ctx, br, after, kept)
			if err != nil {
				_ = recordHead(ctx, br, kept)
				return out, br.unsent(err, kept)
			}
			if hash != "" {
				committed = true
				out.Commits = append(out.Commits, hash)
			}
		case domain.StatusTodo:
			f.printf("↺ %s not finished (failure %d of %d) · %s\n", after.ID, after.FailureCount, plan.StallThreshold, stats)
		case domain.StatusBlocked:
			f.printf("✗ %s BLOCKED: %s · %s\n", after.ID, after.BlockedReason, stats)
		case domain.StatusProposed:
			f.printf("⤺ %s sent back to PROPOSED · %s\n", after.ID, stats)
		default:
			f.printf("• %s is %s · %s\n", after.ID, after.Status, stats)
		}
		if err := recordHead(ctx, br, kept); errors.Is(err, remote.ErrUnreachable) {
			return out, br.unsent(err, kept)
		}
		if committed && pushes(r.Config) {
			if err := br.push(ctx); err != nil {
				return out, stopped(ctx, &out, f, err)
			}
		}
	}

	if previous != nil {
		if dirty, err := repo.Dirty(ctx); err == nil && len(dirty) > 0 {
			f.printf("■ uncommitted changes from %s (%s) are left in the working tree\n", previous.ID, previous.Status)
		}
	}
	remaining, err := r.collectRemaining(ctx, milestoneID, &out)
	if err != nil {
		return out, err
	}
	if limitHit {
		next, err := r.Service.NextTask(ctx, milestoneID)
		if err != nil {
			return out, err
		}
		if next != nil {
			out.StopReason = StopIterationLimit
			f.printf("■ loop.max_iterations (%d) reached; %s is still loopable\n", plan.MaxIterations, next.ID)
			return out, fmt.Errorf("%w: loop.max_iterations (%d) reached with %s still loopable; rerun to continue",
				errs.ErrNeedsHuman, plan.MaxIterations, next.ID)
		}
	}

	m, err := r.Service.GetMilestone(ctx, milestoneID)
	if err != nil {
		return out, err
	}
	ref := plan.Milestone.ID
	if m.Status == domain.MilestoneDone {
		out.StopReason = StopCompleted
		switch {
		case plan.OneOff:
			f.printf("■ %s is %s; next: %s pr create --task %s\n", ref, m.Status, names.Binary, ref)
		case plan.InitiativeBranch != "":
			f.printf("■ %s is %s; next: %s milestone merge %s\n", ref, m.Status, names.Binary, ref)
		default:
			f.printf("■ %s is %s; next: %s pr create --milestone %s\n", ref, m.Status, names.Binary, ref)
		}
		return out, nil
	}
	out.StopReason = StopNeedsHuman
	for _, line := range remaining {
		f.printf("■ %s\n", line)
	}
	detail := strings.Join(remaining, "; ")
	if detail == "" {
		detail = "the milestone is " + m.Status
		if plan.OneOff {
			detail = "the task is " + m.Status
		}
	}
	see := fmt.Sprintf("task list --milestone %s", ref)
	if plan.OneOff {
		see = "task show " + ref
	}
	return out, fmt.Errorf("%w: %s stopped: %s; see `%s %s`",
		errs.ErrNeedsHuman, ref, detail, names.Binary, see)
}

// runSession writes the prompt, opens the transcript and runs one session. A
// failure to write either is reported on the feed and does not stop the run.
func (r Runner) runSession(ctx context.Context, ws executor.Workspace, plan Plan, task service.TaskView, iter int, prompt string, started time.Time, out *Outcome, f feed) (harness.Result, error) {
	runDir := filepath.Join(r.ProjectDir, names.ProjectDir, "runs", plan.Milestone.ID)
	base := filepath.Join(runDir, fmt.Sprintf("%s-%02d-%s", started.Format("20060102-150405"), iter, task.ID))

	var transcript io.Writer
	var file *os.File
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		f.printf("! could not create %s: %v\n", runDir, err)
	} else {
		if err := os.WriteFile(base+".prompt.md", []byte(prompt), 0o644); err != nil {
			f.printf("! could not save the prompt: %v\n", err)
		} else {
			out.Logs = append(out.Logs, base+".prompt.md")
		}
		if file, err = os.Create(base + ".jsonl"); err != nil {
			f.printf("! could not create the transcript: %v\n", err)
			file = nil
		} else {
			transcript = file
			out.Logs = append(out.Logs, base+".jsonl")
		}
	}

	marker := SessionMarker(config.StoreIdentity(r.ProjectDir, r.Config), plan.MilestoneID, plan.OneOff)
	res, err := ws.RunSession(ctx, executor.Session{
		Step:       config.StepLoop,
		Model:      plan.Model,
		Prompt:     prompt,
		Env:        []string{names.LoopSessionEnv + "=" + marker},
		Transcript: transcript,
		OnEvent:    f.event,
	})
	if file != nil {
		if cerr := file.Close(); cerr != nil {
			f.printf("! closing the transcript: %v\n", cerr)
		}
	}
	return res, err
}

// finishSession reloads the task after its session. A task still IN_PROGRESS
// goes back to TODO, counting a failure; the service blocks it at the stall
// threshold. runErr is the session's error, if any. read reports whether the
// task could be reloaded.
func (r Runner) finishSession(ctx context.Context, taskID int64, res harness.Result, runErr error) (after service.TaskView, read bool, err error) {
	after, err = r.Service.GetTask(ctx, taskID)
	if err != nil {
		return after, false, err
	}
	if after.Status != string(domain.StatusInProgress) {
		return after, true, nil
	}
	reason := ""
	if runErr != nil {
		reason = runErr.Error()
	} else {
		reason = sessionReason(res)
	}
	after, err = r.Service.SetTaskStatus(ctx, taskID, domain.StatusTodo, domain.CleanText(reason))
	return after, true, err
}

// collectRemaining records the milestone's BLOCKED and PROPOSED tasks in out
// and returns a line for each.
func (r Runner) collectRemaining(ctx context.Context, milestoneID int64, out *Outcome) ([]string, error) {
	tasks, err := r.Service.ListTasks(ctx, service.TaskFilter{
		MilestoneID: milestoneID,
		Statuses:    []domain.Status{domain.StatusBlocked, domain.StatusProposed},
	})
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, t := range tasks {
		if t.Status == string(domain.StatusBlocked) {
			out.Blocked = append(out.Blocked, t.ID)
			lines = append(lines, fmt.Sprintf("%s BLOCKED: %s", t.ID, t.BlockedReason))
		} else {
			out.Proposed = append(out.Proposed, t.ID)
			lines = append(lines, fmt.Sprintf("%s needs articulation (PROPOSED)", t.ID))
		}
	}
	return lines, nil
}

// interrupted records an interruption; detail precedes "rerun to resume".
func interrupted(ctx context.Context, out *Outcome, f feed, detail string) error {
	out.StopReason = StopInterrupted
	f.printf("■ interrupted; %srerun to resume\n", detail)
	return fmt.Errorf("loop interrupted: %w", ctx.Err())
}

// sessionReason explains why a session that ended normally left its task
// IN_PROGRESS.
func sessionReason(res harness.Result) string {
	var why string
	switch {
	case !res.Completed:
		why = fmt.Sprintf("the session ended without a result (exit code %d)", res.ExitCode)
	case res.ExitCode != 0:
		why = fmt.Sprintf("the session exited with code %d", res.ExitCode)
	case res.IsError:
		why = "the session ended with an error result"
		if res.Subtype != "" {
			why += " (" + res.Subtype + ")"
		}
	case res.Subtype != "" && res.Subtype != "success":
		why = "the session stopped with " + res.Subtype
	default:
		why = "the session ended without setting a status"
	}
	if s := strings.Join(strings.Fields(res.Summary), " "); s != "" {
		if rs := []rune(s); len(rs) > reasonRunes {
			s = string(rs[:reasonRunes-1]) + "…"
		}
		why += ": " + s
	}
	return why
}
