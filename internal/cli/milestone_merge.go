package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/basebranch"
	"github.com/bengearig/ralph/internal/names"
)

func (b *builder) milestoneMergeCommand() *cobra.Command {
	var dryRun, deleteBranch bool
	cmd := &cobra.Command{
		Use:   "merge <milestone-or-task-id>",
		Short: "Fast-forward a finished milestone or one-off task into its base branch",
		Long: fmt.Sprintf(`Fast-forwards the base branch to the branch of a milestone (M-n) or of a one-off
task (T-n), whose pull request was not merged on the hosting service. A task
that belongs to a milestone is refused with the milestone to use instead. For a
milestone of an initiative that has its own branch, that initiative branch is
fast-forwarded instead of the repository's base branch.

The milestone or task must be DONE with no drift (see %[1]s milestone reconcile), and
the working tree must be clean. Merging never creates a merge commit and never
pushes. If a fast-forward is not possible, merge says why; rebase the milestone's
branch onto the branch it merges into first. It takes no action while a loop is
running, and in a connected clone it refuses (exit code 3) work another clone has
claimed.

A connected clone first fetches the milestone's recorded branch from git.remote,
creating the local branch or fast-forwarding it. It refuses (exit code 3) when
the fetch fails, when the two have diverged, when the recorded head is found
neither here nor on the remote, or when the branch is checked out with
uncommitted changes. --dry-run fetches but moves no local branch.

A repository base branch is switched to and left checked out. An initiative
branch moves without switching: your checkout is left as it is, a checked-out
initiative branch is updated in place, and one checked out in another work tree
is refused.

--delete-branch removes the milestone's branch after a successful merge. For a
repository base it uses git's safe delete only; for an initiative branch it
deletes only a branch that the initiative branch contains. If the delete is
refused, the branch is kept and a warning says so. --dry-run runs every check
and prints what would happen, changing nothing.

A milestone is recorded as merged in the plan only once it is in the repository's
base branch: by a successful merge into it, or when this command finds an already
merged milestone there that is not yet recorded. Merging into an initiative
branch records nothing; %[1]s sync records it once the work reaches the base
branch. A dry run records nothing.

Merging is a person's action, so there is no MCP tool for it.

Exit codes: 0 on success or when the milestone is already merged, 3 when it
needs a person, 1 on errors.`, names.Binary),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				w, wa, err := a.workArg(ctx, args[0])
				if err != nil {
					return err
				}
				return wa.mergeMilestone(ctx, w.MilestoneID, basebranch.MergeOptions{DeleteBranch: deleteBranch, DryRun: dryRun})
			})
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print what would happen and change nothing")
	cmd.Flags().BoolVar(&deleteBranch, "delete-branch", false, "after merging, delete the milestone's branch (only when the merge target contains it)")
	return cmd
}

func (a *app) mergeMilestone(ctx context.Context, id int64, opts basebranch.MergeOptions) error {
	res, err := basebranch.Merge(ctx, a.application, a.cfg, a.projectDir, id, opts)
	if err != nil {
		return err
	}
	for _, w := range res.Warnings {
		_, _ = fmt.Fprintf(a.rt.Err, "warning: %s\n", w)
	}
	if a.json {
		return writeJSON(a.rt.Out, res)
	}
	target := res.BaseBranch
	if res.BaseIsInitiativeBranch {
		target = "initiative branch " + target
	}
	if res.AlreadyMerged {
		if _, err := fmt.Fprintf(a.rt.Out, "%s is already merged into %s\n", res.Milestone, target); err != nil {
			return err
		}
		return a.printMergeRecorded(res)
	}
	verb := "merged"
	if res.DryRun {
		verb = "would merge"
	}
	if _, err := fmt.Fprintf(a.rt.Out, "%s %s into %s: %s..%s\n", verb, res.Milestone, target, shortHash(res.From), shortHash(res.To)); err != nil {
		return err
	}
	var branchLine string
	switch {
	case res.DryRun && opts.DeleteBranch:
		branchLine = "would delete branch " + res.Branch
	case res.DryRun:
		branchLine = "would keep branch " + res.Branch
	case res.BranchDeleted:
		branchLine = "deleted branch " + res.Branch
	default:
		branchLine = "branch " + res.Branch + " kept"
	}
	if _, err := fmt.Fprintln(a.rt.Out, branchLine); err != nil {
		return err
	}
	if res.DryRun {
		_, err := fmt.Fprintln(a.rt.Out, "dry run: nothing changed")
		return err
	}
	return a.printMergeRecorded(res)
}

func (a *app) printMergeRecorded(res basebranch.MergeResult) error {
	if !res.MergedRecorded {
		return nil
	}
	_, err := fmt.Fprintln(a.rt.Out, "recorded as merged")
	return err
}
