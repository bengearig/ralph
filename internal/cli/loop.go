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
	"github.com/bengearig/ralph/internal/stalebase"
	"github.com/bengearig/ralph/internal/store"
)

// newLoopHarness builds the loop's harness; tests replace it.
var newLoopHarness = harness.ForStep

const bypassPermissionsMode = "bypassPermissions"

func (b *builder) loopCommand() *cobra.Command {
	var milestone string
	var dryRun, showPrompt, force bool
	cmd := &cobra.Command{
		Use:   "loop --milestone M-n",
		Short: "Run the RALPH loop over a milestone's tasks",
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

--dry-run prints the plan and changes nothing; with --show-prompt it includes
the first iteration's prompt.`, names.ProjectDir),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			id, err := parseID(domain.KindMilestone, milestone)
			if err != nil {
				return fmt.Errorf("--milestone: %w", err)
			}
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.loopMilestone(ctx, id, loopOptions{dryRun: dryRun, showPrompt: showPrompt, force: force})
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&milestone, "milestone", "", "milestone to run, e.g. M-1")
	f.BoolVar(&dryRun, "dry-run", false, "print the plan without running anything")
	f.BoolVar(&showPrompt, "show-prompt", false, "with --dry-run, include the first iteration's prompt")
	f.BoolVar(&force, "force", false, "ignore unmerged milestone dependencies and the stale-base check")
	_ = cmd.MarkFlagRequired("milestone")
	return cmd
}

type loopOptions struct {
	dryRun, showPrompt, force bool
}

func (a *app) warn(msg string) {
	_, _ = fmt.Fprintf(a.rt.Err, "warning: %s\n", msg)
}

func (a *app) loopMilestone(ctx context.Context, id int64, opts loopOptions) error {
	baseWarnings, err := a.guardBase(ctx, id, opts)
	if err != nil {
		return err
	}
	h, res, err := newLoopHarness(a.cfg, config.StepLoop)
	if err != nil {
		return err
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
		return err
	}
	plan.Warnings = append(baseWarnings, plan.Warnings...)
	if opts.dryRun {
		if a.json {
			return writeJSON(a.rt.Out, plan)
		}
		return a.printPlan(plan, opts.showPrompt)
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
			return errors.Join(runErr, err)
		}
	} else if out.Iterations > 0 {
		if _, err := fmt.Fprintf(a.rt.Out, "%s: %s after %d iteration(s); %d done, %d commit(s), %d blocked, %d proposed, %s\n",
			out.Milestone, out.StopReason, out.Iterations, len(out.Done), len(out.Commits),
			len(out.Blocked), len(out.Proposed), loop.FormatCost(out.CostUSD)); err != nil {
			return errors.Join(runErr, err)
		}
	}
	if out.StopReason == loop.StopInterrupted {
		return fmt.Errorf("%w: %w", errs.ErrInterrupted, ctx.Err())
	}
	return runErr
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
	err := writeKeyValues(a.rt.Out, []keyValue{
		{"milestone", plan.Milestone.ID + "  " + plan.Milestone.Title},
		{"initiative", plan.Initiative.ID + "  " + plan.Initiative.Title},
		{"branch", fmt.Sprintf("%s (from %s)", plan.Branch, plan.BaseBranch)},
		{"harness", fmt.Sprintf("%s, model %s", plan.Harness, model)},
		{"command", strings.Join(plan.Command, " ") + "  < prompt on stdin"},
		{"policy", fmt.Sprintf("max %d iterations, stall after %d failures, commit per task: %t, commit trailer: %t",
			plan.MaxIterations, plan.StallThreshold, plan.CommitPerTask, plan.CommitTrailer)},
	})
	if err != nil {
		return err
	}
	for _, w := range plan.Warnings {
		a.warn(w)
	}
	if len(plan.Tasks) == 0 {
		_, err := fmt.Fprintf(a.rt.Out, "\n%s\n", loop.ErrNothingToLoop)
		return err
	}
	if _, err := fmt.Fprintln(a.rt.Out); err != nil {
		return err
	}
	if err := writeTaskTable(a.rt.Out, plan.Tasks); err != nil {
		return err
	}
	if showPrompt {
		_, err := fmt.Fprintf(a.rt.Out, "\n--- first iteration prompt ---\n%s", plan.FirstPrompt)
		return err
	}
	return nil
}
