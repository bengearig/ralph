package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/executor"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/harness"
	_ "github.com/bengearig/ralph/internal/harness/claudecode" // registers the claude_code harness
	"github.com/bengearig/ralph/internal/loop"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/stalebase"
)

// newLoopHarness builds the loop's harness; tests replace it.
var newLoopHarness = harness.ForStep

type harnessLookup func(*config.Config, config.Step) (harness.Harness, config.StepResolution, error)

const bypassPermissionsMode = "bypassPermissions"

func (b *builder) loopCommand() *cobra.Command {
	var milestone, initiative, task string
	var dryRun, showPrompt, force, merge bool
	cmd := &cobra.Command{
		Use:   "loop (--milestone M-n | --initiative I-n [--merge] | --task T-n)",
		Short: "Run the RALPH loop over a milestone's tasks or a one-off task",
		Long: fmt.Sprintf(`Runs one fresh, headless harness session per task on the milestone's branch,
committing each task that reaches DONE. BLOCKED and PROPOSED tasks are skipped.
The loop stops when nothing loopable remains or loop.max_iterations is reached.

Exit codes: 0 when the milestone is done, 3 when a person is needed (BLOCKED or
PROPOSED tasks, the iteration limit, an unmerged dependency, a stale base or a
failed push), 1 on errors, 130 when interrupted. An interrupted run leaves its task
IN_PROGRESS; rerun to resume it. Progress goes to stderr and full transcripts
to %s/runs/.

Sessions record optional or unrequired work as SUGGESTION notes rather than
creating tasks for it. Each is reported as it appears, and the run ends by
listing those it made, for any stop reason; with --json they are in the
suggestions field. Nothing is created from them.

The loop refuses while a milestone this one depends on is not merged, and
while the local base branch is behind or diverged from its remote (git.stale_base
sync fast-forwards a behind branch instead). --force skips both checks.

One run works at a time in a project. In a connected clone the run also claims
its milestone or one-off task on the server, and releases the claim when it
ends; --initiative claims each milestone while it runs it. The loop refuses
(exit code 3) work another clone has claimed, naming the principal, host and
start time. A claim never lapses: a rerun in the same checkout takes its own
back, and %[2]s loop release ends one left elsewhere. A dry run claims nothing
and reports another clone's claim.

The loop works only on milestones and one-off tasks of the work tree's
repository: the project's primary one, or in a connected clone the one
remote.repository names. It refuses one of another repository, naming it, and
starts from its own repository's base branch. --initiative stops at such a
milestone (exit code 3) unless it is recorded as merged, and a dependency in
another repository counts as merged only when recorded so. Initiative branches
are kept in the primary repository only, so a clone of another one refuses
--merge (exit code 3) when there is a milestone to run or merge.

Before working a milestone with a recorded branch, a connected clone fetches it
from git.remote, creating the local branch or fast-forwarding it, never resetting
it. It refuses (exit code 3) when the fetch fails, when the two have diverged,
when the recorded head is found neither here nor on the remote (see
remote.push_after_task), or when the branch is checked out with uncommitted
changes; --force does not skip this.

With remote.push_after_task true, the default, a connected clone pushes the
milestone's or one-off's branch to git.remote after each task commit, never
forced, and sets it as the upstream. A run first pushes what an earlier one left
unpushed, even with nothing left to loop. A failed push keeps the commit and its
record and stops the run (exit code 3) with git's reason. A local project's loop
never pushes.

A connected clone keeps what it has yet to report to the server in
%[1]s/unreported.json. When the server cannot be reached the run stops (exit
code 1), keeping the commit and counting no failure against the task. The next
loop run in the checkout, of any milestone, reports it before new work, first
committing the changes of a task that finished unseen. It refuses (exit code 3),
keeping the file, when the server contradicts the result (the task reopened or
cancelled, another commit or head recorded, the milestone deleted or claimed by
another clone), when those changes are no longer as the task left them on the
branch, or when the file is corrupt.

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

With --initiative I-n --merge the loop carries on: it runs each ready milestone,
merges each finished one into the initiative's own branch, and repeats until the
initiative is complete or a milestone needs a person. It creates that branch
(git.initiative_branch_template) from the local base branch before its first
run or merge, without checking it out, or adopts an unrecorded branch of that
name that has no commits of its own. Creating it is refused (exit code 3) when
a milestone belongs to a repository other than the primary one, or records a
pull request that is not merged into the base branch. The initiative branch is
not pushed, the base branch is not merged into, and the starting branch stays
checked out.
loop.max_iterations applies to each milestone. --force never skips a merge
refusal. With --json one document describes every step and the result;
progress goes to stderr. --dry-run creates and records nothing. It exits 0 when
the initiative is complete, 3 when a person is needed, 130 when interrupted and
1 on other errors.

With --task T-n the loop runs a one-off task (one created without a milestone,
for example with %[2]s task quick) on its own branch. A task that belongs to a
milestone is refused with the milestone to run instead.`, names.ProjectDir, names.Binary),
		Example: fmt.Sprintf(`  %[1]s loop --milestone M-1
  %[1]s loop --initiative I-1 --merge --dry-run
  %[1]s loop --initiative I-1 --merge`, names.Binary),
		Args: cobra.NoArgs,
		PreRunE: func(*cobra.Command, []string) error {
			if merge && initiative == "" {
				return errors.New("--merge requires --initiative")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts := loopOptions{dryRun: dryRun, showPrompt: showPrompt, force: force, merge: merge}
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
	f.BoolVar(&merge, "merge", false, "with --initiative, run and merge milestones into the initiative branch until it is complete")
	cmd.MarkFlagsOneRequired("milestone", "initiative", "task")
	cmd.MarkFlagsMutuallyExclusive("milestone", "initiative", "task")
	cmd.AddCommand(b.loopReleaseCommand())
	return cmd
}

type loopOptions struct {
	dryRun, showPrompt, force, merge bool
	// inChain leaves the JSON result to the chain's one document.
	inChain bool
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
		Service:      a.application,
		Harness:      h,
		Config:       a.cfg,
		ProjectDir:   a.projectDir,
		Force:        opts.force,
		WarnOnly:     opts.dryRun,
		Dependencies: loop.PlanDependencies(a.application, a.cfg, a.projectDir),
	}.Plan(ctx, id)
	if err != nil {
		return loop.Outcome{}, err
	}
	plan.Warnings = append(baseWarnings, plan.Warnings...)
	if opts.dryRun {
		claimed, err := a.claimWarnings(ctx, id)
		if err != nil {
			return loop.Outcome{}, err
		}
		plan.Warnings = append(plan.Warnings, claimed...)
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
		Service:    a.application,
		Claims:     a.claims,
		Config:     a.cfg,
		ProjectDir: a.projectDir,
		Executor:   executor.NewLocal(a.projectDir, h),
		Out:        a.rt.Err,
	}.Run(ctx, plan)
	switch {
	case a.json && opts.inChain:
	case a.json:
		if err := writeJSON(a.rt.Out, out); err != nil {
			return out, errors.Join(runErr, err)
		}
	case out.Iterations > 0:
		if _, err := fmt.Fprintf(a.rt.Out, "%s: %s after %d iteration(s); %d done, %d commit(s), %d blocked, %d proposed, %s\n",
			out.Milestone, out.StopReason, out.Iterations, len(out.Done), len(out.Commits),
			len(out.Blocked), len(out.Proposed), loop.FormatCost(out.CostUSD)); err != nil {
			return out, errors.Join(runErr, err)
		}
	}
	if !a.json && !opts.inChain {
		if err := loop.WriteSuggestions(a.rt.Out, out.Suggestions); err != nil {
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
// it cannot. With --merge it hands over to the chain.
func (a *app) loopInitiative(ctx context.Context, id int64, opts loopOptions) error {
	if opts.merge && !opts.dryRun {
		return a.loopChain(ctx, id, opts)
	}
	baseWarnings, err := a.guardInitiativeBase(ctx, id, opts)
	if err != nil {
		return err
	}
	opts.baseChecked = true
	entries, err := loop.Overview(ctx, a.application, a.cfg, a.projectDir, id, opts.force)
	if err != nil {
		return err
	}
	step := loop.NextStep(entries, opts.merge)
	if opts.dryRun {
		return a.printChain(ctx, id, opts, entries, step, baseWarnings)
	}
	next := newChainNext(step)
	switch step.Action {
	case loop.ActionComplete:
		return a.printComplete(ctx, id, func(format string, args ...any) error {
			_, err := fmt.Fprintf(a.rt.Out, format, args...)
			return err
		})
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
	out, err := a.loopMilestone(ctx, mID, opts)
	if err == nil && out.StopReason == loop.StopCompleted && !a.json {
		_, err = fmt.Fprintf(a.rt.Out, "%s is DONE; review it, then merge it and run %s loop --initiative %s again for the next one\n",
			next.Milestone, names.Binary, domain.FormatID(domain.KindInitiative, id))
	}
	return err
}

// guardInitiativeBase applies the stale base guard to the base branch of the
// initiative's first milestone that is not cancelled and is in this repository.
func (a *app) guardInitiativeBase(ctx context.Context, id int64, opts loopOptions) ([]string, error) {
	ms, err := a.application.ListMilestones(ctx, id, service.ListOptions{})
	if err != nil {
		return nil, err
	}
	for _, m := range ms {
		if m.Status == domain.MilestoneCancelled {
			continue
		}
		mID, err := parseID(domain.KindMilestone, m.ID)
		if err != nil {
			return nil, err
		}
		warnings, err := a.guardBase(ctx, mID, opts)
		if _, other := errors.AsType[*drift.OtherRepositoryError](err); other {
			continue
		}
		return warnings, err
	}
	return nil, nil
}

func (a *app) printComplete(ctx context.Context, id int64, printf func(string, ...any) error) error {
	i, err := a.application.GetInitiative(ctx, id)
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("initiative %s is complete: every milestone is merged or cancelled", i.ID)
	if i.Branch != "" {
		msg += fmt.Sprintf("; the work is on branch %s; next: %s pr create --initiative %s", i.Branch, names.Binary, i.ID)
	}
	return printf("%s\n", msg)
}

// printChain is the dry run of loop --initiative.
func (a *app) printChain(ctx context.Context, id int64, opts loopOptions, entries []loop.ChainEntry, step loop.ChainStep, warnings []string) error {
	next := newChainNext(step)
	var branch string
	if opts.merge {
		var err error
		if branch, err = loop.ResolveInitiativeBranch(ctx, a.application, a.cfg, id); err != nil {
			return err
		}
		more, err := a.previewChainStep(ctx, id, step)
		if err != nil {
			return err
		}
		warnings = append(warnings, more...)
	}
	if step.Entry != nil {
		mID, err := parseID(domain.KindMilestone, step.Entry.Milestone)
		if err != nil {
			return err
		}
		claimed, err := a.claimWarnings(ctx, mID)
		if err != nil {
			return err
		}
		warnings = append(warnings, claimed...)
	}
	for _, w := range warnings {
		a.warn(w)
	}
	if a.json {
		return writeJSON(a.rt.Out, struct {
			Initiative       string            `json:"initiative"`
			InitiativeBranch string            `json:"initiative_branch,omitempty"`
			Entries          []loop.ChainEntry `json:"entries"`
			Next             chainNext         `json:"next"`
		}{domain.FormatID(domain.KindInitiative, id), branch, entries, next})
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
	var err error
	switch step.Action {
	case loop.ActionRun:
		_, err = fmt.Fprintf(a.rt.Out, "next: run %s\n", next.Milestone)
	case loop.ActionMerge:
		_, err = fmt.Fprintf(a.rt.Out, "next: merge %s into %s\n", next.Milestone, branch)
	case loop.ActionStop:
		_, err = fmt.Fprintf(a.rt.Out, "next: stop at %s\n", next.stopMessage())
	default:
		_, err = fmt.Fprintln(a.rt.Out, "next: complete")
	}
	return err
}

// previewChainStep returns what would refuse the chain's next run or merge
// step before it starts.
func (a *app) previewChainStep(ctx context.Context, id int64, step loop.ChainStep) ([]string, error) {
	if step.Action != loop.ActionRun && step.Action != loop.ActionMerge {
		return nil, nil
	}
	_, err := loop.CheckInitiativeBranch(ctx, a.application, a.cfg, a.projectDir, id)
	if errors.Is(err, errs.ErrNeedsHuman) {
		return []string{"would refuse: " + strings.TrimPrefix(err.Error(), errs.ErrNeedsHuman.Error()+": ")}, nil
	}
	if err != nil || step.Action != loop.ActionRun {
		return nil, err
	}
	mID, err := parseID(domain.KindMilestone, step.Entry.Milestone)
	if err != nil {
		return nil, err
	}
	plan, err := loop.Planner{
		Service:    a.application,
		Config:     a.cfg,
		ProjectDir: a.projectDir,
		Force:      true,
		WarnOnly:   true,
	}.Plan(ctx, mID)
	if err != nil || plan.CatchUp == "" {
		return nil, err
	}
	return []string{plan.CatchUp}, nil
}

// claimWarnings reports another clone's claim on the milestone, for a dry run.
func (a *app) claimWarnings(ctx context.Context, milestoneID int64) ([]string, error) {
	claims, err := application.ForeignClaims(ctx, a.application, a.cfg, a.projectDir)
	if err != nil {
		return nil, err
	}
	if c, ok := claims[milestoneID]; ok {
		return []string{"would refuse: " + application.ClaimReason(c)}, nil
	}
	return nil, nil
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
	current, err := drift.CurrentRepository(a.cfg)
	if err != nil {
		return nil, err
	}
	rec, err := drift.CheckRepository(ctx, a.application, id, current)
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
