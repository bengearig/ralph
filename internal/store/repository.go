package store

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
)

// MilestoneRepository returns the repository a milestone lives in: its own
// when RepositoryID is set, otherwise the primary repository of its project.
// A project without a primary repository yields an error wrapping ErrNotFound.
func MilestoneRepository(ctx context.Context, st Store, m domain.Milestone) (domain.Repository, error) {
	var repo domain.Repository
	err := st.InTx(ctx, func(tx Store) error {
		if m.RepositoryID != nil {
			r, err := tx.GetRepository(ctx, *m.RepositoryID)
			if err != nil {
				return fmt.Errorf("get repository %d of milestone %q: %w", *m.RepositoryID, m.Slug, err)
			}
			repo = r
			return nil
		}

		in, err := tx.GetInitiative(ctx, m.InitiativeID)
		if err != nil {
			return fmt.Errorf("get initiative %d of milestone %q: %w", m.InitiativeID, m.Slug, err)
		}
		repos, err := tx.ListRepositories(ctx, in.ProjectID)
		if err != nil {
			return fmt.Errorf("list repositories of project %d: %w", in.ProjectID, err)
		}
		for _, r := range repos {
			if r.Primary {
				repo = r
				return nil
			}
		}

		p, err := tx.GetProject(ctx, in.ProjectID)
		if err != nil {
			return fmt.Errorf("get project %d: %w", in.ProjectID, err)
		}
		return fmt.Errorf("project %q has no primary repository: %w", p.Slug, ErrNotFound)
	})
	if err != nil {
		return domain.Repository{}, err
	}
	return repo, nil
}
