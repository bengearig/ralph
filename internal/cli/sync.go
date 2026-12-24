package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bengearig/ralph/internal/basebranch"
	"github.com/bengearig/ralph/internal/git"
)

func (b *builder) syncCommand() *cobra.Command {
	var dryRun, deleteBranches bool
	cmd := &cobra.Command{
		Annotations: map[string]string{annotationNotConnected: "true"},
		Use:         "sync",
		Short:       "Fast-forward the base branch to its remote",
		Long: `Brings the local base branch up to date with its remote (git.remote) by
fast-forward only. It is the base branch of the project's primary repository, or
in a connected clone of the repository remote.repository names.

Sync fetches only that one branch from that one remote, then fast-forwards the
local branch to it. It never pushes, never creates a merge commit, never
rewrites history, never deletes anything unless --delete-branches says so, and
never switches branches. A local base branch that is ahead of the remote is
left alone with a warning. If the branches have diverged, or the base branch is
checked out with uncommitted changes, sync says why and changes nothing. It
takes no action while a loop is running. In a connected clone, a milestone
another clone has claimed is not recorded as merged, nor is its initiative's
branch retired, and a warning names the claim.

--dry-run makes every check, the fetch included (which updates only the
remote-tracking branch), and prints what would happen without moving the base
branch.

Sync also retires initiative branches: once the base branch holds the work of an
initiative's branch, whether by a merge commit, a fast-forward, a squash or a
rebase, sync forgets the record, so the initiative works from the base branch
again. A finished milestone without commits of its own (with
loop.commit_per_task on) leaves nothing a squash or rebase merge could show, so
sync records it as merged when it retires the branch on the strength of the
other milestones. Pull request records on milestones are kept. A recorded branch
that does not exist locally is left alone with a warning. --dry-run reports the
branches that would be retired and records nothing.

--delete-branches removes the local branches of the milestones this sync
merged and of the initiatives it retires. Only those branches are considered,
with git's safe delete, locally only; a branch git refuses to delete (for
example a squash-merged branch git does not see as merged) is kept with a
warning.

Unless --dry-run is set, sync also records every finished milestone it finds
merged into the local base branch, so the plan knows the milestone merged.
Milestones of other repositories are skipped. Initiative branches are kept in the
primary repository only, so a clone of another one retires none.

Syncing is a person's action, so there is no MCP tool for it.

Exit codes: 0 when synced or already current, 3 when it needs a person, 1 on
errors.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return b.withApp(cmd, func(ctx context.Context, a *app) error {
				return a.syncBase(ctx, basebranch.SyncOptions{DryRun: dryRun, DeleteBranches: deleteBranches})
			})
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "fetch and check, then print what would happen without moving the branch")
	cmd.Flags().BoolVar(&deleteBranches, "delete-branches", false, "remove the local branches of the milestones this sync brought in and the initiatives it retires, with git's safe delete")
	return cmd
}

func (a *app) syncBase(ctx context.Context, opts basebranch.SyncOptions) error {
	res, err := basebranch.Sync(ctx, a.application, a.cfg, a.projectDir, opts)
	if err != nil {
		return err
	}
	for _, w := range res.Warnings {
		_, _ = fmt.Fprintf(a.rt.Err, "warning: %s\n", w)
	}
	if a.json {
		return writeJSON(a.rt.Out, res)
	}
	upstream := res.Remote + "/" + res.BaseBranch
	switch {
	case res.Synced:
		if _, err := fmt.Fprintf(a.rt.Out, "fast-forwarded %s to %s: %s..%s (%d commit(s))\n", res.BaseBranch, upstream, shortHash(res.From), shortHash(res.To), res.Behind); err != nil {
			return err
		}
		if err := a.printMerged(res, "merged:", opts.DeleteBranches); err != nil {
			return err
		}
	case res.DryRun && res.State == git.BaseBehind:
		if _, err := fmt.Fprintf(a.rt.Out, "would fast-forward %s to %s: %s..%s (%d commit(s))\n", res.BaseBranch, upstream, shortHash(res.From), shortHash(res.To), res.Behind); err != nil {
			return err
		}
		if err := a.printMerged(res, "would be merged:", opts.DeleteBranches); err != nil {
			return err
		}
	case res.State == git.BaseCurrent:
		if _, err := fmt.Fprintf(a.rt.Out, "%s is already up to date with %s\n", res.BaseBranch, upstream); err != nil {
			return err
		}
	}
	if err := a.printRecorded(res); err != nil {
		return err
	}
	return a.printRetired(res, opts.DeleteBranches)
}

func (a *app) printRecorded(res basebranch.SyncResult) error {
	if len(res.RecordedMerges) == 0 {
		return nil
	}
	_, err := fmt.Fprintf(a.rt.Out, "recorded merged: %s\n", strings.Join(res.RecordedMerges, ", "))
	return err
}

func (a *app) printMerged(res basebranch.SyncResult, verb string, deleteBranches bool) error {
	for _, m := range res.NewlyMerged {
		kept := "already deleted"
		if m.BranchExists {
			kept = "kept locally"
		}
		if _, err := fmt.Fprintf(a.rt.Out, "%s %s (branch %s, %s)\n", verb, m.ID, m.Branch, kept); err != nil {
			return err
		}
		if !deleteBranches || !m.BranchExists {
			continue
		}
		if err := a.printDeletion(res, m.Branch, m.BranchDeleted); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) printRetired(res basebranch.SyncResult, deleteBranches bool) error {
	verb := "retired"
	if res.DryRun {
		verb = "would retire"
	}
	for _, b := range res.RetiredBranches {
		if _, err := fmt.Fprintf(a.rt.Out, "%s initiative branch %s of %s\n", verb, b.Branch, b.Initiative); err != nil {
			return err
		}
		if !deleteBranches {
			continue
		}
		if err := a.printDeletion(res, b.Branch, b.Deleted); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) printDeletion(res basebranch.SyncResult, branch string, deleted bool) error {
	var line string
	switch {
	case res.DryRun && branch == res.BaseBranch:
		line = "would keep branch " + branch
	case res.DryRun:
		line = "would delete branch " + branch
	case deleted:
		line = "deleted branch " + branch
	default:
		line = "kept branch " + branch
	}
	_, err := fmt.Fprintf(a.rt.Out, "  %s\n", line)
	return err
}
