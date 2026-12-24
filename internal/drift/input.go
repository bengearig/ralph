package drift

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/gitnaming"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
)

// EffectiveBase is the initiative's branch when it records one, else the
// repository's base branch.
func EffectiveBase(g domain.InitiativeGit, repo service.RepositoryView) string {
	if g.Branch != "" {
		return g.Branch
	}
	return repo.BaseBranch
}

// currentRepository is the repository of the work tree: in a connected clone the
// one remote.repository names, else the primary.
func currentRepository(cfg *config.Config) (string, error) {
	if cfg.Remote.URL == "" {
		return PrimaryRepository, nil
	}
	if cfg.Remote.Repository == "" {
		return "", fmt.Errorf("%w: remote.repository is not set; run `%s connect`", domain.ErrInvalid, names.Binary)
	}
	return cfg.Remote.Repository, nil
}

// NewInput builds the Input for a milestone of the project whose work tree
// holds projectDir. It returns store.ErrNotFound for another project's
// milestone and an error wrapping domain.ErrInvalid for a milestone outside
// the work tree's repository or a repository without a base branch.
func NewInput(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, milestoneID int64) (Input, error) {
	// Refuses a one-off's hidden milestone unless svc can see it.
	if _, err := svc.GetMilestone(ctx, milestoneID); err != nil {
		return Input{}, err
	}
	return NewWorkInput(ctx, svc, cfg, projectDir, milestoneID)
}

// NewWorkInput is NewInput for a milestone the caller found among all work, so
// it may be a one-off's hidden one.
func NewWorkInput(ctx context.Context, svc application.Application, cfg *config.Config, projectDir string, milestoneID int64) (Input, error) {
	w, err := svc.WorkOf(ctx, milestoneID)
	if err != nil {
		return Input{}, err
	}
	current, err := currentRepository(cfg)
	if err != nil {
		return Input{}, err
	}
	repo, err := CheckRepository(ctx, svc, milestoneID, current)
	if err != nil {
		return Input{}, err
	}
	if strings.TrimSpace(repo.BaseBranch) == "" {
		return Input{}, fmt.Errorf("%w: repository %q has no base branch", domain.ErrInvalid, repo.Name)
	}
	initiative, err := svc.MilestoneInitiativeGit(ctx, milestoneID)
	if err != nil {
		return Input{}, err
	}
	// Initiative branches are kept in the primary repository only.
	if !repo.Primary {
		initiative = domain.InitiativeGit{}
	}
	work, err := git.Open(ctx, projectDir)
	if err != nil {
		return Input{}, err
	}
	iRef, mRef := w.NamingRefs()
	branch, err := gitnaming.LookupMilestoneBranch(ctx, svc, cfg.Git.BranchTemplate, iRef, mRef, "")
	if err != nil {
		return Input{}, err
	}
	subjects, err := gitnaming.Subjects(cfg.Git.CommitTemplate, iRef, mRef)
	if err != nil {
		return Input{}, err
	}
	return Input{
		Service:        svc,
		Repo:           work,
		MilestoneID:    milestoneID,
		BaseBranch:     EffectiveBase(initiative, repo),
		RepositoryBase: repo.BaseBranch,
		// A one-off has no milestone to count as merged.
		EmptyDoneMerged: cfg.Loop.CommitPerTask && !w.OneOff,
		Remote:          cfg.Git.Remote,
		TemplateBranch:  branch,
		Subjects: func(t service.TaskView) []string {
			return subjects(gitnaming.LookupTask(ctx, svc, gitnaming.TaskRef{ID: t.ID, Title: t.Title}))
		},
	}, nil
}
