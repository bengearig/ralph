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
		Use:   "sync",
		Short: "Fast-forward the base branch to its remote",
		Long: `Brings the local base branch (the base branch of the project's primary
repository) up to date with its remote (git.remote) by fast-forward only.

Sync fetches only that one branch from that one remote, then fast-forwards the
local branch to it. It never pushes, never creates a merge commit, never
rewrites history, never deletes anything unless --delete-branches says so, and
never switches branches. A local base branch that is ahead of the remote is
left alone with a warning. If the branches have diverged, or the base branch is
checked out with uncommitted changes, sync says why and changes nothing. It
takes no action while a loop is running.

--dry-run makes every check, the fetch included (which updates only the
remote-tracking branch), and prints what would happen without moving the base
branch.

--delete-branches removes the local branches of the milestones this sync
merged. Only those branches are considered, with git's safe delete, locally
only; a branch git refuses to delete (for example a squash-merged branch git
does not see as merged) is kept with a warning.

Unless --dry-run is set, sync also records every finished milestone it finds
merged into the local base branch, so the plan knows the milestone merged.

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
	cmd.Flags().BoolVar(&deleteBranches, "delete-branches", false, "remove the local branches of the milestones this sync brought in, with git's safe delete")
	return cmd
}

func (a *app) syncBase(ctx context.Context, opts basebranch.SyncOptions) error {
	res, err := basebranch.Sync(ctx, a.svc, a.cfg, a.projectDir, opts)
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
		return a.printRecorded(res)
	case res.DryRun && res.State == git.BaseBehind:
		if _, err := fmt.Fprintf(a.rt.Out, "would fast-forward %s to %s: %s..%s (%d commit(s))\n", res.BaseBranch, upstream, shortHash(res.From), shortHash(res.To), res.Behind); err != nil {
			return err
		}
		return a.printMerged(res, "would be merged:", opts.DeleteBranches)
	case res.State == git.BaseCurrent:
		if _, err := fmt.Fprintf(a.rt.Out, "%s is already up to date with %s\n", res.BaseBranch, upstream); err != nil {
			return err
		}
	}
	return a.printRecorded(res)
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
		var line string
		switch {
		case res.DryRun && m.Branch == res.BaseBranch:
			line = "would keep branch " + m.Branch
		case res.DryRun:
			line = "would delete branch " + m.Branch
		case m.BranchDeleted:
			line = "deleted branch " + m.Branch
		default:
			line = "kept branch " + m.Branch
		}
		if _, err := fmt.Fprintf(a.rt.Out, "  %s\n", line); err != nil {
			return err
		}
	}
	return nil
}
