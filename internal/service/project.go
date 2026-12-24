package service

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/store"
)

const defaultBaseBranch = "main"

// RepositoryInput is the input of AddRepository. An empty BaseBranch means
// main.
type RepositoryInput struct {
	Name, RemoteURL, BaseBranch string
	Primary                     bool
}

// RepositoryPatch changes the fields that are set. A blank name or base
// branch is invalid; a remote URL may be set to empty.
type RepositoryPatch struct {
	Name, RemoteURL, BaseBranch *string
}

func (s *Service) ownRepository(ctx context.Context, id int64) (domain.Repository, error) {
	r, err := s.store.GetRepository(ctx, id)
	if err != nil {
		return domain.Repository{}, asMissing(err, "repository", id)
	}
	if r.ProjectID != s.projectID {
		return domain.Repository{}, notFound("repository", id)
	}
	return r, nil
}

// checkRemoteURL refuses a URL to be bound that carries credentials, without
// repeating any of it.
func checkRemoteURL(url string) error {
	if pr.CarriesCredentials(url) {
		return fmt.Errorf("%w: a remote URL must not carry credentials, a query or a fragment (an ssh user name is allowed)", domain.ErrInvalid)
	}
	return nil
}

// GetProject returns the service's project with its repositories, the primary
// first and then by ascending ID.
func (s *Service) GetProject(ctx context.Context) (ProjectView, error) {
	p, err := s.store.GetProject(ctx, s.projectID)
	if err != nil {
		return ProjectView{}, err
	}
	repos, err := s.store.ListRepositories(ctx, s.projectID)
	if err != nil {
		return ProjectView{}, err
	}
	return NewProjectView(p, repos), nil
}

// NewProjectView is the view of a project bound to the repositories, the primary
// one listed first.
func NewProjectView(p domain.Project, repos []domain.Repository) ProjectView {
	repos = slices.Clone(repos)
	slices.SortStableFunc(repos, func(a, b domain.Repository) int {
		switch {
		case a.Primary == b.Primary:
			return 0
		case a.Primary:
			return -1
		}
		return 1
	})
	view := ProjectView{
		ID:           domain.FormatID(domain.KindProject, p.ID),
		Slug:         p.Slug,
		Name:         p.Name,
		ArchivedAt:   tsIfSet(p.ArchivedAt),
		Repositories: make([]RepositoryView, 0, len(repos)),
	}
	for _, r := range repos {
		view.Repositories = append(view.Repositories, repositoryView(r))
	}
	return view
}

// AddRepository binds a repository to the project. The first repository of a
// project is primary whatever Primary says. It returns an error wrapping
// domain.ErrInvalid for a blank name or a remote URL with credentials and
// store.ErrConflict for a name in use.
func (s *Service) AddRepository(ctx context.Context, in RepositoryInput) (RepositoryView, error) {
	if err := domain.RequireText("name", in.Name); err != nil {
		return RepositoryView{}, err
	}
	remote := strings.TrimSpace(in.RemoteURL)
	if err := checkRemoteURL(remote); err != nil {
		return RepositoryView{}, err
	}
	branch := strings.TrimSpace(in.BaseBranch)
	if branch == "" {
		branch = defaultBaseBranch
	}
	var view RepositoryView
	err := s.transaction(ctx, func(tx *Service) error {
		r := domain.Repository{
			ProjectID:  tx.projectID,
			Name:       strings.TrimSpace(in.Name),
			RemoteURL:  remote,
			BaseBranch: branch,
		}
		if err := tx.store.CreateRepository(ctx, &r); err != nil {
			return err
		}
		if in.Primary && !r.Primary {
			if err := tx.store.SetPrimaryRepository(ctx, r.ID); err != nil {
				return err
			}
		}
		got, err := tx.store.GetRepository(ctx, r.ID)
		if err != nil {
			return err
		}
		view = repositoryView(got)
		return nil
	})
	return view, err
}

// UpdateRepository changes the fields of a repository that are set. It returns
// store.ErrNotFound for a repository of another project, an error wrapping
// domain.ErrInvalid for a blank name or base branch or a remote URL with
// credentials and store.ErrConflict for a name in use.
func (s *Service) UpdateRepository(ctx context.Context, id int64, p RepositoryPatch) (RepositoryView, error) {
	var view RepositoryView
	err := s.transaction(ctx, func(tx *Service) error {
		r, err := tx.ownRepository(ctx, id)
		if err != nil {
			return err
		}
		if p.Name != nil {
			if err := domain.RequireText("name", *p.Name); err != nil {
				return err
			}
			r.Name = strings.TrimSpace(*p.Name)
		}
		if p.RemoteURL != nil {
			r.RemoteURL = strings.TrimSpace(*p.RemoteURL)
			if err := checkRemoteURL(r.RemoteURL); err != nil {
				return err
			}
		}
		if p.BaseBranch != nil {
			if err := domain.RequireText("base branch", *p.BaseBranch); err != nil {
				return err
			}
			r.BaseBranch = strings.TrimSpace(*p.BaseBranch)
		}
		if err := tx.store.UpdateRepository(ctx, &r); err != nil {
			return err
		}
		got, err := tx.store.GetRepository(ctx, id)
		if err != nil {
			return err
		}
		view = repositoryView(got)
		return nil
	})
	return view, err
}

// SetPrimaryRepository makes a repository the project's primary; doing it to
// the primary changes nothing.
func (s *Service) SetPrimaryRepository(ctx context.Context, id int64) (RepositoryView, error) {
	var view RepositoryView
	err := s.transaction(ctx, func(tx *Service) error {
		r, err := tx.ownRepository(ctx, id)
		if err != nil {
			return err
		}
		if !r.Primary {
			if err := tx.store.SetPrimaryRepository(ctx, id); err != nil {
				return err
			}
		}
		got, err := tx.store.GetRepository(ctx, id)
		if err != nil {
			return err
		}
		view = repositoryView(got)
		return nil
	})
	return view, err
}

// RemoveRepository deletes a repository. It returns store.ErrConflict for the
// primary repository and for one a milestone uses.
func (s *Service) RemoveRepository(ctx context.Context, id int64) error {
	return s.transaction(ctx, func(tx *Service) error {
		r, err := tx.ownRepository(ctx, id)
		if err != nil {
			return err
		}
		name := domain.FormatID(domain.KindRepository, id)
		if r.Primary {
			return fmt.Errorf("%w: %s is the primary repository; make another one primary first", store.ErrConflict, name)
		}
		milestones, err := tx.store.ListMilestones(ctx, store.MilestoneFilter{ProjectID: tx.projectID})
		if err != nil {
			return err
		}
		var users []string
		for _, m := range milestones {
			if m.RepositoryID != nil && *m.RepositoryID == id {
				w, err := tx.WorkOf(ctx, m.ID)
				if err != nil {
					return err
				}
				users = append(users, w.DisplayID)
			}
		}
		if len(users) > 0 {
			return fmt.Errorf("%w: %s is used by %s", store.ErrConflict, name, strings.Join(users, ", "))
		}
		return tx.store.DeleteRepository(ctx, id)
	})
}
