package drift

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/gitnaming"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// NewInput builds the Input for a milestone of the project whose work tree
// holds projectDir. It returns store.ErrNotFound for another project's
// milestone and an error wrapping domain.ErrInvalid for a milestone outside
// the project's primary repository or a repository without a base branch.
func NewInput(ctx context.Context, svc *service.Service, cfg *config.Config, projectDir string, milestoneID int64) (Input, error) {
	view, err := svc.GetMilestone(ctx, milestoneID)
	if err != nil {
		return Input{}, err
	}
	st := svc.Store()
	m, err := st.GetMilestone(ctx, milestoneID)
	if err != nil {
		return Input{}, err
	}
	repo, err := store.MilestoneRepository(ctx, st, m)
	if err != nil {
		return Input{}, err
	}
	if !repo.Primary {
		return Input{}, fmt.Errorf("%w: %s belongs to repository %q, which is not the project's primary repository; git commands work on the project's own work tree only",
			domain.ErrInvalid, view.ID, repo.Name)
	}
	if strings.TrimSpace(repo.BaseBranch) == "" {
		return Input{}, fmt.Errorf("%w: repository %q has no base branch", domain.ErrInvalid, repo.Name)
	}
	work, err := git.Open(ctx, projectDir)
	if err != nil {
		return Input{}, err
	}
	initiative, err := st.GetInitiative(ctx, m.InitiativeID)
	if err != nil {
		return Input{}, err
	}
	iRef := gitnaming.Ref{ID: domain.FormatID(domain.KindInitiative, initiative.ID), Slug: initiative.Slug, Title: initiative.Title}
	mRef := gitnaming.Ref{ID: view.ID, Slug: m.Slug, Title: m.Title}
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
		BaseBranch:     repo.BaseBranch,
		Remote:         cfg.Git.Remote,
		TemplateBranch: branch,
		Subjects: func(t service.TaskView) []string {
			return subjects(gitnaming.LookupTask(ctx, svc, gitnaming.TaskRef{ID: t.ID, Title: t.Title}))
		},
	}, nil
}
