package drift

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

// PrimaryRepository, as the current repository of CheckRepository, is that of
// a local run: the project's primary repository.
const PrimaryRepository = ""

// OtherRepositoryError refuses a milestone outside the repository of the work
// tree. It wraps domain.ErrInvalid.
type OtherRepositoryError struct {
	// Work is the milestone's display ID, the task ID for a one-off.
	Work, Repository, Current string
}

func (e *OtherRepositoryError) Error() string {
	want := "the project's primary repository"
	if e.Current != PrimaryRepository {
		want = fmt.Sprintf("repository %q", e.Current)
	}
	return fmt.Sprintf("%v: %s belongs to repository %q, which is not %s; git commands work on the project's own work tree only",
		domain.ErrInvalid, e.Work, e.Repository, want)
}

func (e *OtherRepositoryError) Unwrap() error { return domain.ErrInvalid }

// CheckRepository returns the repository of a milestone of the project, and an
// *OtherRepositoryError when it is not current, which names a repository or is
// PrimaryRepository.
func CheckRepository(ctx context.Context, svc *service.Service, milestoneID int64, current string) (domain.Repository, error) {
	w, err := svc.WorkOf(ctx, milestoneID)
	if err != nil {
		return domain.Repository{}, err
	}
	st := svc.Store()
	m, err := st.GetMilestone(ctx, milestoneID)
	if err != nil {
		return domain.Repository{}, err
	}
	repo, err := store.MilestoneRepository(ctx, st, m)
	if err != nil {
		return domain.Repository{}, err
	}
	if current == PrimaryRepository && !repo.Primary || current != PrimaryRepository && repo.Name != current {
		return repo, &OtherRepositoryError{Work: w.DisplayID, Repository: repo.Name, Current: current}
	}
	return repo, nil
}
