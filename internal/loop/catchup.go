package loop

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// baseMove is a fast-forward of an initiative branch to its repository base.
type baseMove struct {
	branch, base string
	// source is the ref of base that branch moves to.
	source   string
	from, to string
}

// needsCatchUp reports whether preparing the milestone's branch would create
// it, or could fast-forward it because it has no work of its own: nothing that
// the refs in contains lack.
func needsCatchUp(ctx context.Context, repo git.Repo, svc application.Application, m service.MilestoneView, branch, current string, contains []string) (bool, error) {
	exists, err := repo.BranchExists(ctx, branch)
	if err != nil {
		return false, err
	}
	if m.Branch == "" {
		return !exists, nil
	}
	if !exists || m.HeadCommit == "" || m.HeadCommit != m.BaseCommit {
		return false, nil
	}
	id, err := domain.ParseID(domain.KindMilestone, m.ID)
	if err != nil {
		return false, err
	}
	done, err := svc.ListTasks(ctx, service.TaskFilter{MilestoneID: id, IncludeArchived: true, Statuses: []domain.Status{domain.StatusDone}})
	if err != nil || len(done) > 0 {
		return false, err
	}
	// Unfinished work in the tree keeps the branch where it is.
	if current == branch {
		dirty, err := repo.Dirty(ctx)
		if err != nil || len(dirty) > 0 {
			return false, err
		}
	}
	tip, err := repo.RevParse(ctx, "refs/heads/"+branch)
	if err != nil || tip == m.BaseCommit {
		return err == nil, err
	}
	for _, ref := range contains {
		if ok, err := repo.IsAncestor(ctx, tip, ref); err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

// planCatchUp returns the fast-forward the initiative branch needs before the
// milestone starts on it, or nil. A refusal wraps errs.ErrNeedsHuman.
func planCatchUp(ctx context.Context, repo git.Repo, svc application.Application, remote string, plan Plan, m service.MilestoneView, base, current string) (*baseMove, error) {
	branch := plan.InitiativeBranch
	ref := "refs/heads/" + branch
	exists, err := repo.BranchExists(ctx, branch)
	if err != nil {
		return nil, err
	}
	source, err := firstRef(ctx, repo, remote, base)
	if err != nil {
		return nil, err
	}
	if source == "" {
		return nil, fmt.Errorf("base branch %q not found locally or on %s", base, remote)
	}
	contains := []string{source}
	if exists {
		contains = append(contains, ref)
	}
	needed, err := needsCatchUp(ctx, repo, svc, m, plan.Branch, current, contains)
	if err != nil || !needed {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("%w: initiative branch %s of %s does not exist locally; restore it, or run: %s initiative drop-branch %s",
			errs.ErrNeedsHuman, branch, plan.Initiative.ID, names.Binary, plan.Initiative.ID)
	}
	if ok, err := repo.IsAncestor(ctx, source, ref); err != nil || ok {
		return nil, err
	}
	behind, err := repo.IsAncestor(ctx, ref, source)
	if err != nil {
		return nil, err
	}
	if !behind {
		return nil, fmt.Errorf("%w: %s has commits that %s lacks; run git switch %s && git merge %s, then rerun",
			errs.ErrNeedsHuman, base, branch, branch, base)
	}
	move := &baseMove{branch: branch, base: base, source: source}
	if move.from, err = repo.RevParse(ctx, ref); err != nil {
		return nil, err
	}
	if move.to, err = repo.RevParse(ctx, source); err != nil {
		return nil, err
	}
	return move, nil
}

func (m baseMove) refusal(err error) error {
	return fmt.Errorf("%w: could not fast-forward %s to %s: %w", errs.ErrNeedsHuman, m.branch, m.base, err)
}

// catchUp brings the initiative branch up to the repository base, before the
// milestone branch is created from it or fast-forwarded to it.
func (r branchRun) catchUp(ctx context.Context, id int64, m service.MilestoneView, current string) error {
	if current != r.plan.Branch {
		// Switching to the milestone branch will refuse; move nothing first.
		dirty, err := r.repo.Dirty(ctx)
		if err != nil || len(dirty) > 0 {
			return err
		}
	}
	initiative, err := r.svc.MilestoneInitiativeGit(ctx, id)
	if err != nil {
		return err
	}
	if initiative.Branch != r.plan.InitiativeBranch {
		return fmt.Errorf("%s's initiative branch changed since planning; plan again", r.plan.Milestone.ID)
	}
	repo, err := r.svc.MilestoneRepository(ctx, id)
	if err != nil {
		return err
	}
	move, err := planCatchUp(ctx, r.repo, r.svc, r.cfg.Git.Remote, r.plan, m, repo.BaseBranch, current)
	if err == nil && move != nil {
		if ferr := r.repo.FastForwardFrom(ctx, move.branch, move.source); ferr != nil {
			err = move.refusal(ferr)
		}
	}
	if err != nil {
		if errors.Is(err, errs.ErrNeedsHuman) {
			r.feed.printf("■ %v\n", err)
		}
		return err
	}
	if move == nil {
		return nil
	}
	r.feed.printf("! fast-forwarded %s to %s (%s)\n", move.branch, move.base, shortHash(move.to))
	// A base commit that was the tip still marks a branch without work.
	if move.from != initiative.BaseCommit {
		return nil
	}
	g := domain.InitiativeGit{Branch: move.branch, BaseCommit: move.to}
	iID, err := domain.ParseID(domain.KindInitiative, m.InitiativeID)
	if err != nil {
		return err
	}
	if err := r.svc.RecordInitiativeGit(ctx, iID, g); err != nil {
		return fmt.Errorf("recording the base of %s: %w", move.branch, err)
	}
	return nil
}

// previewCatchUp is the dry run of catchUp: a warning, or "" when nothing
// would happen.
func (p Planner) previewCatchUp(ctx context.Context, plan Plan, m service.MilestoneView, base string) (string, error) {
	repo, err := git.Open(ctx, p.ProjectDir)
	if err != nil {
		return "", err
	}
	current, err := repo.CurrentBranch(ctx)
	if err != nil {
		return "", err
	}
	move, err := planCatchUp(ctx, repo, p.Service, p.Config.Git.Remote, plan, m, base, current)
	if err == nil && move != nil {
		if cerr := repo.CheckFastForwardFrom(ctx, move.branch, move.source); cerr != nil {
			err = move.refusal(cerr)
		}
	}
	switch {
	case errors.Is(err, errs.ErrNeedsHuman):
		return "would refuse: " + strings.TrimPrefix(err.Error(), errs.ErrNeedsHuman.Error()+": "), nil
	case err != nil || move == nil:
		return "", err
	}
	return fmt.Sprintf("would fast-forward %s to %s", move.branch, move.base), nil
}
