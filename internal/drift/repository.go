package drift

import (
	"context"
	"fmt"
	"slices"

	"github.com/bengearig/ralph/internal/application"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/service"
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
	if e.Current != PrimaryRepository {
		return fmt.Sprintf("%v: %s belongs to repository %q, but this clone is of repository %q; run this in a clone of %q",
			domain.ErrInvalid, e.Work, e.Repository, e.Current, e.Repository)
	}
	return fmt.Sprintf("%v: %s belongs to repository %q, which is not the project's primary repository; git commands work on the project's own work tree only",
		domain.ErrInvalid, e.Work, e.Repository)
}

func (e *OtherRepositoryError) Unwrap() error { return domain.ErrInvalid }

// CurrentRepository names the repository of the work tree: in a connected clone
// the one remote.repository names, else PrimaryRepository.
func CurrentRepository(cfg *config.Config) (string, error) {
	if cfg.Remote.URL == "" {
		return PrimaryRepository, nil
	}
	if cfg.Remote.Repository == "" {
		return "", fmt.Errorf("%w: remote.repository is not set; run `%s connect`", domain.ErrInvalid, names.Binary)
	}
	return cfg.Remote.Repository, nil
}

// WorkTreeRepository returns the repository of the work tree.
func WorkTreeRepository(ctx context.Context, svc application.Application, cfg *config.Config) (service.RepositoryView, error) {
	current, err := CurrentRepository(cfg)
	if err != nil {
		return service.RepositoryView{}, err
	}
	return findRepository(ctx, svc, current)
}

// InitiativeRepository returns the primary repository, the only one that keeps
// initiative branches. From a work tree of another it returns an error wrapping
// errs.ErrNeedsHuman.
func InitiativeRepository(ctx context.Context, svc application.Application, cfg *config.Config) (service.RepositoryView, error) {
	repo, err := WorkTreeRepository(ctx, svc, cfg)
	if err != nil || repo.Primary {
		return repo, err
	}
	primary, err := findRepository(ctx, svc, PrimaryRepository)
	if err != nil {
		return service.RepositoryView{}, err
	}
	return service.RepositoryView{}, fmt.Errorf("%w: initiative branches are kept in the primary repository %q, but this clone is of repository %q; run this in a clone of %q",
		errs.ErrNeedsHuman, primary.Name, repo.Name, primary.Name)
}

// InitiativeGit returns the initiative branch record that applies to a
// milestone of repo, which is none outside the primary repository.
func InitiativeGit(ctx context.Context, svc application.Application, milestoneID int64, repo service.RepositoryView) (domain.InitiativeGit, error) {
	if !repo.Primary {
		return domain.InitiativeGit{}, nil
	}
	return svc.MilestoneInitiativeGit(ctx, milestoneID)
}

func findRepository(ctx context.Context, svc application.Application, current string) (service.RepositoryView, error) {
	p, err := svc.GetProject(ctx)
	if err != nil {
		return service.RepositoryView{}, err
	}
	i := slices.IndexFunc(p.Repositories, func(r service.RepositoryView) bool {
		if current == PrimaryRepository {
			return r.Primary
		}
		return r.Name == current
	})
	switch {
	case i >= 0:
		return p.Repositories[i], nil
	case current == PrimaryRepository:
		return service.RepositoryView{}, fmt.Errorf("%w: the project has no primary repository", domain.ErrInvalid)
	}
	return service.RepositoryView{}, fmt.Errorf("%w: remote.repository %q is not a repository of the project on the server; run `%s connect` again",
		domain.ErrInvalid, current, names.Binary)
}

// CheckRepository returns the repository of a milestone of the project, and an
// *OtherRepositoryError when it is not current, which names a repository or is
// PrimaryRepository. A current that names no repository of the project is
// reported as such.
func CheckRepository(ctx context.Context, svc application.Application, milestoneID int64, current string) (service.RepositoryView, error) {
	w, err := svc.WorkOf(ctx, milestoneID)
	if err != nil {
		return service.RepositoryView{}, err
	}
	repo, err := svc.MilestoneRepository(ctx, milestoneID)
	if err != nil {
		return service.RepositoryView{}, err
	}
	if current == PrimaryRepository && !repo.Primary || current != PrimaryRepository && repo.Name != current {
		if current != PrimaryRepository {
			if _, err := findRepository(ctx, svc, current); err != nil {
				return repo, err
			}
		}
		return repo, &OtherRepositoryError{Work: w.DisplayID, Repository: repo.Name, Current: current}
	}
	return repo, nil
}
