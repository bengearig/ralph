package loop

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/drift"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/gitnaming"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// InitiativeBranch is an initiative's branch, and what has to happen before it
// can be worked on.
type InitiativeBranch struct {
	Name string
	// Base is the repository base a new or adopted branch starts from. It is
	// empty when the branch is already recorded.
	Base    string
	Adopted bool
}

// ResolveInitiativeBranch returns the initiative's recorded branch, or the name
// the configured template gives it.
func ResolveInitiativeBranch(ctx context.Context, svc application.Application, cfg *config.Config, initiativeID int64) (string, error) {
	i, err := svc.GetInitiative(ctx, initiativeID)
	if err != nil {
		return "", err
	}
	return branchName(ctx, svc, cfg, i)
}

func branchName(ctx context.Context, svc application.Application, cfg *config.Config, i service.InitiativeView) (string, error) {
	return gitnaming.LookupInitiativeBranch(ctx, svc, cfg.Git.InitiativeBranchTemplate,
		gitnaming.Ref{ID: i.ID, Slug: i.Slug, Title: i.Title}, i.Branch)
}

// CheckInitiativeBranch reports how the initiative branch stands without
// changing anything. A reason it cannot be worked on wraps errs.ErrNeedsHuman.
func CheckInitiativeBranch(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, initiativeID int64) (InitiativeBranch, error) {
	var b InitiativeBranch
	i, err := svc.GetInitiative(ctx, initiativeID)
	if err != nil {
		return b, err
	}
	if b.Name, err = branchName(ctx, svc, cfg, i); err != nil {
		return b, err
	}
	if _, err := drift.InitiativeRepository(ctx, svc, cfg); err != nil {
		return b, err
	}
	repo, err := git.Open(ctx, projectDir)
	if err != nil {
		return b, err
	}
	exists, err := repo.BranchExists(ctx, b.Name)
	if err != nil {
		return b, err
	}
	if i.Branch != "" {
		if exists {
			return b, nil
		}
		return b, missingInitiativeBranch(ctx, repo, svc, cfg.Git.Remote, initiativeID, b.Name)
	}

	if b.Base, err = newBranchBase(ctx, svc, cfg, projectDir, initiativeID); err != nil {
		return b, err
	}
	if b.Name == b.Base {
		return b, fmt.Errorf("%w: git.initiative_branch_template names the base branch %s", domain.ErrInvalid, b.Base)
	}
	baseRef := "refs/heads/" + b.Base
	if ok, err := repo.RefExists(ctx, baseRef); err != nil {
		return b, err
	} else if !ok {
		return b, fmt.Errorf("base branch %s does not exist locally; creating the initiative branch needs a local %s branch", b.Base, b.Base)
	}
	if !exists {
		return b, nil
	}
	b.Adopted = true
	ok, err := repo.IsAncestor(ctx, "refs/heads/"+b.Name, baseRef)
	if err != nil {
		return b, err
	}
	if !ok {
		return b, fmt.Errorf("%w: branch %s already exists and has commits that %s lacks; delete or rename it, then rerun",
			errs.ErrNeedsHuman, b.Name, b.Base)
	}
	if err := repo.CheckFastForwardFrom(ctx, b.Name, baseRef); err != nil {
		return b, fmt.Errorf("%w: could not fast-forward %s to %s: %w", errs.ErrNeedsHuman, b.Name, b.Base, err)
	}
	return b, nil
}

// EnsureInitiativeBranch creates, or adopts, and records the initiative's branch
// when none is recorded. The branch is not checked out.
func EnsureInitiativeBranch(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, initiativeID int64) (InitiativeBranch, error) {
	b, err := CheckInitiativeBranch(ctx, svc, cfg, projectDir, initiativeID)
	if err != nil || b.Base == "" {
		return b, err
	}
	repo, err := git.Open(ctx, projectDir)
	if err != nil {
		return b, err
	}
	baseRef := "refs/heads/" + b.Base
	if b.Adopted {
		if err := repo.FastForwardFrom(ctx, b.Name, baseRef); err != nil {
			return b, fmt.Errorf("%w: could not fast-forward %s to %s: %w", errs.ErrNeedsHuman, b.Name, b.Base, err)
		}
	} else if err := repo.AddBranch(ctx, b.Name, baseRef); err != nil {
		return b, fmt.Errorf("creating initiative branch %s: %w", b.Name, err)
	}
	tip, err := repo.RevParse(ctx, "refs/heads/"+b.Name)
	if err != nil {
		return b, err
	}
	if err := svc.RecordInitiativeGit(ctx, initiativeID, domain.InitiativeGit{Branch: b.Name, BaseCommit: tip}); err != nil {
		return b, fmt.Errorf("recording initiative branch %s: %w", b.Name, err)
	}
	return b, nil
}

func missingInitiativeBranch(ctx context.Context, repo git.Repo, svc application.Application, remote string, initiativeID int64, branch string) error {
	ref := domain.FormatID(domain.KindInitiative, initiativeID)
	start := remote + "/" + branch
	ok, err := repo.RefExists(ctx, "refs/remotes/"+start)
	if err != nil {
		return err
	}
	if !ok {
		start = "<last commit>"
	}
	return fmt.Errorf("%w: initiative branch %s of %s does not exist locally; restore it with git branch %s %s, or drop it with %s initiative drop-branch %s",
		errs.ErrNeedsHuman, branch, ref, branch, start, names.Binary, ref)
}

// newBranchBase returns the base branch an initiative branch starts from,
// refusing an initiative that cannot have one.
func newBranchBase(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, initiativeID int64) (string, error) {
	iRef := domain.FormatID(domain.KindInitiative, initiativeID)
	views, err := svc.ListMilestones(ctx, initiativeID, service.ListOptions{})
	if err != nil {
		return "", err
	}
	var base string
	var withPR []int64
	for _, v := range views {
		if v.Status == domain.MilestoneCancelled {
			continue
		}
		id, err := domain.ParseID(domain.KindMilestone, v.ID)
		if err != nil {
			return "", err
		}
		repo, err := svc.MilestoneRepository(ctx, id)
		if err != nil {
			return "", err
		}
		if !repo.Primary {
			return "", fmt.Errorf("%w: cannot create an initiative branch for %s: %s belongs to repository %q, which is not the primary repository",
				errs.ErrNeedsHuman, iRef, v.ID, repo.Name)
		}
		base = repo.BaseBranch
		if v.PullRequest != nil && v.MergedAt == "" {
			withPR = append(withPR, id)
		}
	}
	if base == "" {
		return "", fmt.Errorf("%w: %s has no milestone with a base branch", domain.ErrInvalid, iRef)
	}
	for _, id := range withPR {
		in, err := drift.NewInput(ctx, svc, cfg, projectDir, id)
		if err != nil {
			return "", err
		}
		r, err := drift.Check(ctx, in.OnRepositoryBase())
		if err != nil {
			return "", err
		}
		if r.State != drift.StateMerged {
			ref := domain.FormatID(domain.KindMilestone, id)
			return "", fmt.Errorf("%w: cannot create an initiative branch for %s: %s records a pull request and is not merged into %s; merge it, or run %s pr unlink --milestone %s",
				errs.ErrNeedsHuman, iRef, ref, base, names.Binary, ref)
		}
	}
	return base, nil
}
