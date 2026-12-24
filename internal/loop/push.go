package loop

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// pushes reports whether the loop pushes milestone branches: only for the other
// clones of a hosted project.
func pushes(cfg *config.Config) bool {
	return cfg.Remote.URL != "" && cfg.Remote.PushAfterTask
}

// push pushes the milestone branch, never forced. A failure wraps
// errs.ErrNeedsHuman.
func (r branchRun) push(ctx context.Context) error {
	remote, branch := r.cfg.Git.Remote, r.plan.Branch
	res, err := r.repo.PushUnattended(ctx, remote, branch)
	if err != nil {
		return fmt.Errorf("%w: pushing %s to %s failed: %w; the commits are kept; fix the push, then rerun: %s",
			errs.ErrNeedsHuman, branch, remote, err, r.rerun())
	}
	if res.Pushed {
		r.feed.printf("  pushed %s to %s\n", branch, remote)
	}
	return nil
}

// rerun is the command that runs the loop on the plan's work again.
func (r branchRun) rerun() string {
	flag := "--milestone "
	if r.plan.OneOff {
		flag = "--task "
	}
	return names.Binary + " loop " + flag + r.plan.Milestone.ID
}

// pushPending pushes what an earlier run left unpushed on the checked-out
// milestone branch. A branch without commits of its own is not pushed.
func (r branchRun) pushPending(ctx context.Context) error {
	if !pushes(r.cfg) {
		return nil
	}
	id, err := r.milestoneID()
	if err != nil {
		return err
	}
	m, err := r.svc.GetMilestone(ctx, id)
	if err != nil {
		return err
	}
	tip, err := r.repo.RevParse(ctx, "refs/heads/"+r.plan.Branch)
	if err != nil || tip == m.BaseCommit {
		return err
	}
	return r.push(ctx)
}

// stopped ends a run that could not report or push earlier work.
func stopped(ctx context.Context, out *Outcome, f feed, err error) error {
	if ctx.Err() != nil {
		return interrupted(ctx, out, f, "")
	}
	if errors.Is(err, errs.ErrNeedsHuman) {
		out.StopReason = StopNeedsHuman
		f.printf("■ %v\n", err)
	}
	return err
}

// unpushed reports, asking the remote nothing, whether the milestone's branch
// holds commits this clone has yet to push.
func (p Planner) unpushed(ctx context.Context, m service.MilestoneView) (bool, error) {
	if !pushes(p.Config) || m.Branch == "" || m.MergedAt != "" {
		return false, nil
	}
	repo, err := git.Open(ctx, p.ProjectDir)
	if errors.Is(err, git.ErrNotGitRepo) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	exists, err := repo.BranchExists(ctx, m.Branch)
	if err != nil || !exists {
		return false, err
	}
	ref := "refs/heads/" + m.Branch
	tip, err := repo.RevParse(ctx, ref)
	if err != nil || tip == m.BaseCommit {
		return false, err
	}
	remote := p.Config.Git.Remote
	tracking := "refs/remotes/" + remote + "/" + m.Branch
	tracked, err := repo.RefExists(ctx, tracking)
	if err != nil {
		return false, err
	}
	if tracked {
		onRemote, err := repo.IsAncestor(ctx, ref, tracking)
		return !onRemote, err
	}
	// Once pushed, a missing tracking ref means the remote branch was deleted.
	pushed, err := repo.PushedTo(ctx, remote, m.Branch)
	return !pushed, err
}
