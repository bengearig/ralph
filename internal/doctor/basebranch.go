package doctor

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
)

const checkBaseBranch = "git.base-branch"

// baseBranch judges the base branch as stalebase.Ensure does before the loop
// starts, except that it reads what was last fetched.
func baseBranch(ctx context.Context, repo git.Repo, cfg config.GitConfig, branch string) Finding {
	remote := cfg.Remote
	upstream := remote + "/" + branch
	broken := func(err error) Finding { return failure(err.Error(), "resolve the problem git reports") }

	local, err := repo.BranchExists(ctx, branch)
	if err != nil {
		return broken(err)
	}
	tracked, err := repo.RefExists(ctx, "refs/remotes/"+upstream)
	if err != nil {
		return broken(err)
	}
	if !local {
		fix := fmt.Sprintf("create %s with its first commit, or change the repository's base branch with %q",
			branch, names.Binary+" project repo update <id or name> --base-branch <branch>")
		if tracked {
			fix = fmt.Sprintf("run %q", "git branch "+branch+" "+upstream)
		}
		return failure(fmt.Sprintf("base branch %s does not exist locally", branch), fix)
	}
	switch _, err := repo.RemoteURL(ctx, remote); {
	case errors.Is(err, git.ErrNoRemote):
		return failure(fmt.Sprintf("there is no git remote %q; the loop fetches %s from it before it starts and refuses when it cannot",
			remote, branch), fmt.Sprintf("run \"git remote add %s <url>\", or set git.remote to an existing remote", remote))
	case err != nil:
		return broken(err)
	}
	if !tracked {
		return warning(fmt.Sprintf("%s was never fetched, so %s cannot be compared with it; the loop fetches it before it starts "+
			"and refuses when it cannot", upstream, branch), fmt.Sprintf("run %q", "git fetch "+remote+" "+branch))
	}
	st, err := repo.CompareBase(ctx, remote, branch)
	if err != nil {
		return broken(err)
	}

	const asFetched = " as last fetched (nothing was fetched now)"
	switch st.State {
	case git.BaseDiverged:
		return failure(fmt.Sprintf("local %s and %s%s have diverged (%d ahead, %d behind)", branch, upstream, asFetched, st.Ahead, st.Behind),
			fmt.Sprintf("reconcile them by hand, for example with %q", "git pull --rebase "+remote+" "+branch))
	case git.BaseBehind:
		message := fmt.Sprintf("local %s is %d commit(s) behind %s%s", branch, st.Behind, upstream, asFetched)
		sync := fmt.Sprintf("run %q", names.Binary+" sync")
		if cfg.StaleBase == config.StaleBaseSync {
			return warning(message+"; the loop fast-forwards it, unless uncommitted changes are in the way", sync)
		}
		return failure(message, sync+fmt.Sprintf(" (or %q), or set git.stale_base to %s", "git pull --ff-only "+remote+" "+branch, config.StaleBaseSync))
	case git.BaseAhead:
		return ok(fmt.Sprintf("local %s is %d commit(s) ahead of %s%s", branch, st.Ahead, upstream, asFetched))
	}
	return ok(fmt.Sprintf("local %s is level with %s%s", branch, upstream, asFetched))
}
