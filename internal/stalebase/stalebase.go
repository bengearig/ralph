// Package stalebase checks that the local base branch is not behind or
// diverged from its remote before work starts.
package stalebase

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
)

// Input names the repository and the base branch to check.
type Input struct {
	Repo   git.Repo
	Remote string
	Branch string
	// Mode is config.StaleBaseRefuse or config.StaleBaseSync.
	Mode string
}

// Options selects how Ensure behaves.
type Options struct {
	// Force skips the check, fetch included.
	Force bool
	// DryRun fetches but turns every refusal into a warning and never syncs.
	DryRun bool
}

// Result reports what Ensure found and did.
type Result struct {
	Skipped  bool
	Status   git.BaseStatus
	Synced   bool
	Warnings []string
	Notices  []string
}

// Ensure fetches the base branch from the remote and checks that the local
// branch is not behind or diverged, refusing with errs.ErrNeedsHuman otherwise.
// In sync mode a behind branch is fast-forwarded.
func Ensure(ctx context.Context, in Input, opts Options) (Result, error) {
	var res Result
	if in.Mode != config.StaleBaseRefuse && in.Mode != config.StaleBaseSync {
		return res, fmt.Errorf("%w: unknown stale base mode %q (expected %s or %s)", domain.ErrInvalid, in.Mode, config.StaleBaseRefuse, config.StaleBaseSync)
	}
	if strings.TrimSpace(in.Remote) == "" {
		return res, fmt.Errorf("%w: stale base check needs a remote", domain.ErrInvalid)
	}
	if strings.TrimSpace(in.Branch) == "" {
		return res, fmt.Errorf("%w: stale base check needs a branch", domain.ErrInvalid)
	}
	if opts.Force {
		res.Skipped = true
		return res, nil
	}
	remote, branch := in.Remote, in.Branch
	refuse := func(format string, args ...any) (Result, error) {
		msg := fmt.Sprintf(format, args...)
		if opts.DryRun {
			res.Warnings = append(res.Warnings, "would refuse: "+msg)
			return res, nil
		}
		return res, fmt.Errorf("%w: %s", errs.ErrNeedsHuman, msg)
	}
	if err := in.Repo.FetchBranch(ctx, remote, branch); err != nil {
		return refuse("could not fetch %s/%s: %s; fix the remote, or use --force to skip this check", remote, branch, gitMessage(err))
	}
	st, err := in.Repo.CompareBase(ctx, remote, branch)
	if errors.Is(err, git.ErrNoLocalBase) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	res.Status = st
	switch st.State {
	case git.BaseDiverged:
		return refuse("local %s and %s/%s have diverged (%d ahead, %d behind); reconcile them by hand (for example git pull --rebase %s %s), or use --force",
			branch, remote, branch, st.Ahead, st.Behind, remote, branch)
	case git.BaseBehind:
		if in.Mode != config.StaleBaseSync {
			return refuse("local %s is %d commit(s) behind %s/%s; fast-forward it with: %s sync (or git pull --ff-only %s %s), or set git.stale_base to sync, or use --force",
				branch, st.Behind, remote, branch, names.Binary, remote, branch)
		}
		if opts.DryRun {
			res.Warnings = append(res.Warnings, fmt.Sprintf("would fast-forward %s to %s/%s (%d commit(s))", branch, remote, branch, st.Behind))
			return res, nil
		}
		if err := in.Repo.FastForwardBranch(ctx, remote, branch); err != nil {
			return refuse("could not fast-forward %s: %s; fix it by hand: git pull --ff-only %s %s, or use --force", branch, gitMessage(err), remote, branch)
		}
		res.Synced = true
		res.Notices = append(res.Notices, fmt.Sprintf("fast-forwarded %s to %s/%s (%d commit(s))", branch, remote, branch, st.Behind))
	}
	return res, nil
}

func gitMessage(err error) string {
	var ge *git.Error
	if errors.As(err, &ge) {
		return ge.Msg
	}
	return err.Error()
}
