package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/executor"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/harness"
	_ "github.com/bengearig/ralph/internal/harness/claudecode" // registers the claude_code harness
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/stalebase"
	"github.com/bengearig/ralph/internal/store"
)

// newLoopHarness builds the loop's harness; tests replace it.
var newLoopHarness = harness.ForStep

type harnessLookup func(*config.Config, config.Step) (harness.Harness, config.StepResolution, error)

const bypassPermissionsMode = "bypassPermissions"

func (b *builder) loopCommand() *cobra.Command {
	var milestone, initiative, task string
	var dryRun, showPrompt, force bool
	cmd := &cobra.Command{
		Use:   "loop (--milestone M-n | --initiative I-n | --task T-n)",
		Short: "Run the RALPH loop over a milestone's tasks or a one-off task",
		Long: fmt.Sprintf(`Runs one fresh, headless harness session per task on the milestone's branch,
committing each task that reaches DONE. BLOCKED and PROPOSED tasks are skipped.
The loop stops when nothing loopable remains or loop.max_iterations is reached.

Exit codes: 0 when the milestone is done, 3 when a person is needed (BLOCKED or
PROPOSED tasks, the iteration limit, an unmerged dependency or a stale base),
1 on errors, 130 when interrupted. An interrupted run leaves its task
IN_PROGRESS; rerun to resume it. Progress goes to stderr and full transcripts
to %s/runs/.

The loop refuses while a milestone this one depends on is not merged, and
while the local base branch is behind or diverged from its remote (git.stale_base
sync fast-forwards a behind branch instead). --force skips both checks.

In an initiative that has a branch, milestone branches start from it. Before
starting a milestone with no work of its own, the loop fast-forwards that
branch to the base branch, and refuses (exit code 3) when the two have
diverged; --force does not skip this.

--dry-run prints the plan and changes nothing; with --show-prompt it includes
the first iteration's prompt.

With --initiative I-n the loop runs the initiative's next ready milestone, one
per invocation, after checking that earlier milestones are merged or cancelled.
--dry-run shows the ordered milestones and what would happen next. It stops
(exit code 3) at the first milestone that needs a person, including a DONE one
that still needs a merge (%[2]s milestone merge).

With --task T-n the loop runs a one-off task (one created without a milestone,
for example with %[2]s task quick) on its own branch. A task that belongs to a
milestone is refused with the milestone to run instead.`, names.ProjectDir, names.Binary),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts := loopOptions{dryRun: dryRun, showPrompt: showPrompt, force: force}
			if initiative != "" {
				id, err := parseID(domain.KindInitiative, initiative)
				if err != nil {
					return fmt.Errorf("--initiative: %w", err)
				}
				return b.withApp(cmd, func(ctx context.Context, a *app) error {
					return a.loopInitiative(ctx, id, opts)
				})
			}
			if task != "" {
				if _, err := parseID(domain.KindTask, task); err != nil {
					return fmt.Errorf("--task: %w", err)
				}
			} else if _, err := parseID(domain.KindMilestone, milestone); err != nil {
				return fmt.Errorf("--milestone: %w", err)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				w, wa, err := a.work(ctx, milestone, task)
				if err != nil {
					return err
				}
				_, err = wa.loopMilestone(ctx, w.MilestoneID, opts)
				return err
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&milestone, "milestone", "", "milestone to run, e.g. M-1")
	f.BoolVar(&dryRun, "dry-run", false, "print the plan without running anything")
	f.BoolVar(&showPrompt, "show-prompt", false, "with --dry-run, include the first iteration's prompt")
	f.BoolVar(&force, "force", false, "ignore unmerged milestone dependencies and the stale-base check")
	f.StringVar(&initiative, "initiative", "", "initiative to advance by its next ready milestone, e.g. I-1")
	f.StringVar(&task, "task", "", "one-off task to run, e.g. T-12")
	cmd.MarkFlagsOneRequired("milestone", "initiative", "task")
	cmd.MarkFlagsMutuallyExclusive("milestone", "initiative", "task")
	return cmd
}

type loopOptions struct {
	dryRun, showPrompt, force bool
	// baseChecked marks that the stale-base guard already ran.
	baseChecked bool
}

func (a *app) warn(msg string) {
	_, _ = fmt.Fprintf(a.rt.Err, "warning: %s\n", msg)
}

func (a *app) loopMilestone(ctx context.Context, id int64, opts loopOptions) (loop.Outcome, error) {
	var baseWarnings []string
	if !opts.baseChecked {
		var err error
		if baseWarnings, err = a.guardBase(ctx, id, opts); err != nil {
			return loop.Outcome{}, err
		}
	}
	h, res, err := newLoopHarness(a.cfg, config.StepLoop)
	if err != nil {
		return loop.Outcome{}, err
	}
	plan, err := loop.Planner{
		Service:      a.svc,
		Harness:      h,
		Config:       a.cfg,
		ProjectDir:   a.projectDir,
		Force:        opts.force,
		WarnOnly:     opts.dryRun,
		Dependencies: loop.PlanDependencies(a.svc, a.cfg, a.projectDir),
	}.Plan(ctx, id)
	if err != nil {
		return loop.Outcome{}, err
	}
	plan.Warnings = append(baseWarnings, plan.Warnings...)
	if opts.dryRun {
		if a.json {
			return loop.Outcome{}, writeJSON(a.rt.Out, plan)
		}
		return loop.Outcome{}, a.printPlan(plan, opts.showPrompt)
	}
	for _, w := range plan.Warnings {
		a.warn(w)
	}
	if res.Harness == config.HarnessClaudeCode && a.cfg.Harness.ClaudeCode.PermissionMode == bypassPermissionsMode {
		a.warn("harness.claude_code.permission_mode is " + bypassPermissionsMode + ": the agent can run anything unprompted; use only in a sandbox")
	}
	out, runErr := loop.Runner{
		Service:    a.svc,
		Config:     a.cfg,
		ProjectDir: a.projectDir,
		Executor:   executor.NewLocal(a.projectDir, h),
		Out:        a.rt.Err,
	}.Run(ctx, plan)
	if a.json {
		if err := writeJSON(a.rt.Out, out); err != nil {
			return out, errors.Join(runErr, err)
		}
	} else if out.Iterations > 0 {
		if _, err := fmt.Fprintf(a.rt.Out, "%s: %s after %d iteration(s); %d done, %d commit(s), %d blocked, %d proposed, %s\n",
			out.Milestone, out.StopReason, out.Iterations, len(out.Done), len(out.Commits),
			len(out.Blocked), len(out.Proposed), loop.FormatCost(out.CostUSD)); err != nil {
			return out, errors.Join(runErr, err)
		}
	}
	if out.StopReason == loop.StopInterrupted {
		return out, fmt.Errorf("%w: %w", errs.ErrInterrupted, ctx.Err())
	}
	return out, runErr
}

type chainNext struct {
	Action    string `json:"action"`
	Milestone string `json:"milestone,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Fix       string `json:"fix,omitempty"`
}

func newChainNext(step loop.ChainStep) chainNext {
	n := chainNext{Action: step.Action}
	if step.Entry != nil {
		n.Milestone, n.Reason, n.Fix = step.Entry.Milestone, step.Entry.Reason, step.Entry.Fix
	}
	return n
}

func (n chainNext) stopMessage() string {
	return fmt.Sprintf("%s: %s; %s", n.Milestone, n.Reason, n.Fix)
}

// loopInitiative runs the initiative's next ready milestone, or reports why
// it cannot.
func (a *app) loopInitiative(ctx context.Context, id int64, opts loopOptions) error {
	iRef := domain.FormatID(domain.KindInitiative, id)
	ms, err := a.svc.ListMilestones(ctx, id, service.ListOptions{})
	if err != nil {
		return err
	}
	var baseWarnings []string
	for _, m := range ms {
		if m.Status == domain.MilestoneCancelled {
			continue
		}
		mID, err := parseID(domain.KindMilestone, m.ID)
		if err != nil {
			return err
		}
		if baseWarnings, err = a.guardBase(ctx, mID, opts); err != nil {
			return err
		}
		opts.baseChecked = true
		break
	}
	entries, err := loop.Overview(ctx, a.svc, a.cfg, a.projectDir, id, opts.force)
	if err != nil {
		return err
	}
	step := loop.NextStep(entries)
	next := newChainNext(step)
	if opts.dryRun {
		for _, w := range baseWarnings {
			a.warn(w)
		}
		if a.json {
			return writeJSON(a.rt.Out, struct {
				Initiative string            `json:"initiative"`
				Entries    []loop.ChainEntry `json:"entries"`
				Next       chainNext         `json:"next"`
			}{iRef, entries, next})
		}
		rows := make([][]string, 0, len(entries))
		for _, e := range entries {
			rows = append(rows, []string{e.Milestone, e.Status, e.Disposition, e.Reason})
		}
		if len(rows) > 0 {
			if err := writeTable(a.rt.Out, []string{"ID", "STATUS", "DISPOSITION", "REASON"}, rows); err != nil {
				return err
			}
		}
		switch step.Action {
		case loop.ActionRun:
			_, err = fmt.Fprintf(a.rt.Out, "next: run %s\n", next.Milestone)
		case loop.ActionStop:
			_, err = fmt.Fprintf(a.rt.Out, "next: stop at %s\n", next.stopMessage())
		default:
			_, err = fmt.Fprintln(a.rt.Out, "next: complete")
		}
		return err
	}
	switch step.Action {
	case loop.ActionComplete:
		i, err := a.svc.GetInitiative(ctx, id)
		if err != nil {
			return err
		}
		msg := fmt.Sprintf("initiative %s is complete: every milestone is merged or cancelled", iRef)
		if i.Branch != "" {
			msg += "; the work is on branch " + i.Branch
		}
		_, err = fmt.Fprintln(a.rt.Out, msg)
		return err
	case loop.ActionStop:
		msg := "stopped at " + next.stopMessage()
		if _, err := fmt.Fprintln(a.rt.Out, msg); err != nil {
			return err
		}
		return fmt.Errorf("%w: %s", errs.ErrNeedsHuman, msg)
	}
	mID, err := parseID(domain.KindMilestone, next.Milestone)
	if err != nil {
		return err
	}
	for _, w := range baseWarnings {
		a.warn(w)
	}
	opts.baseChecked = true
	out, err := a.loopMilestone(ctx, mID, opts)
	if err == nil && out.StopReason == loop.StopCompleted && !a.json {
		_, err = fmt.Fprintf(a.rt.Out, "%s is DONE; review it, then merge it and run %s loop --initiative %s again for the next one\n",
			next.Milestone, names.Binary, iRef)
	}
	return err
}

// guardBase fetches the milestone's base branch and refuses, or in a dry run
// returns warnings, when the local branch is behind or diverged.
func (a *app) guardBase(ctx context.Context, id int64, opts loopOptions) ([]string, error) {
	repo, err := git.Open(ctx, a.projectDir)
	if err != nil {
		if errors.Is(err, git.ErrNotGitRepo) {
			return nil, fmt.Errorf("the loop needs a git repository: %w", err)
		}
		return nil, err
	}
	st := a.svc.Store()
	m, err := st.GetMilestone(ctx, id)
	if err != nil {
		return nil, err
	}
	rec, err := store.MilestoneRepository(ctx, st, m)
	if err != nil {
		return nil, err
	}
	res, err := stalebase.Ensure(ctx, stalebase.Input{
		Repo:   repo,
		Remote: a.cfg.Git.Remote,
		Branch: rec.BaseBranch,
		Mode:   a.cfg.Git.StaleBase,
	}, stalebase.Options{Force: opts.force, DryRun: opts.dryRun})
	if err != nil {
		return nil, err
	}
	for _, n := range res.Notices {
		_, _ = fmt.Fprintln(a.rt.Err, n)
	}
	return res.Warnings, nil
}

func (a *app) printPlan(plan loop.Plan, showPrompt bool) error {
	model := plan.Model
	if model == "" {
		model = "(harness default)"
	}
	head := []keyValue{
		{"milestone", plan.Milestone.ID + "  " + plan.Milestone.Title},
		{"initiative", plan.Initiative.ID + "  " + plan.Initiative.Title},
	}
	if plan.OneOff {
		head = []keyValue{{"task", plan.Milestone.ID + "  " + plan.Milestone.Title}}
	}
	err := writeKeyValues(a.rt.Out, append(head, []keyValue{
		{"branch", fmt.Sprintf("%s (from %s)", plan.Branch, plan.BaseBranch)},
		{"harness", fmt.Sprintf("%s, model %s", plan.Harness, model)},
		{"command", strings.Join(plan.Command, " ") + "  < prompt on stdin"},
		{"policy", fmt.Sprintf("max %d iterations, stall after %d failures, commit per task: %t, commit trailer: %t",
			plan.MaxIterations, plan.StallThreshold, plan.CommitPerTask, plan.CommitTrailer)},
	}...))
	if err != nil {
		return err
	}
	for _, w := range plan.Warnings {
		a.warn(w)
	}
	if len(plan.Tasks) == 0 {
		msg := loop.ErrNothingToLoop.Error()
		if plan.OneOff {
			msg += " (" + plan.Milestone.ID + ")"
		}
		_, err := fmt.Fprintf(a.rt.Out, "\n%s\n", msg)
		return err
	}
	if _, err := fmt.Fprintln(a.rt.Out); err != nil {
		return err
	}
	if err := writeTaskTable(a.rt.Out, plan.Tasks, false); err != nil {
		return err
	}
	if showPrompt {
		_, err := fmt.Fprintf(a.rt.Out, "\n--- first iteration prompt ---\n%s", plan.FirstPrompt)
		return err
	}
	return nil
}
