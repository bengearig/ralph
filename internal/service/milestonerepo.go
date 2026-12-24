package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

// MilestoneRepository returns the repository of a milestone of any work, a
// one-off's hidden one included.
func (s *Service) MilestoneRepository(ctx context.Context, milestoneID int64) (RepositoryView, error) {
	m, _, err := s.WithImplicit().ownMilestone(ctx, milestoneID)
	if err != nil {
		return RepositoryView{}, err
	}
	r, err := store.MilestoneRepository(ctx, s.store, m)
	if err != nil {
		return RepositoryView{}, err
	}
	return repositoryView(r), nil
}

// repositoryRef resolves a repository of the project by name. It is nil for the
// primary repository, which an empty name also means.
func (s *Service) repositoryRef(ctx context.Context, name string) (*int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}
	repos, err := s.store.ListRepositories(ctx, s.projectID)
	if err != nil {
		return nil, err
	}
	for _, r := range repos {
		if r.Name != name {
			continue
		}
		if r.Primary {
			return nil, nil
		}
		return &r.ID, nil
	}
	return nil, fmt.Errorf("%w: repository %q is not bound to this project", domain.ErrInvalid, name)
}

// repositoryName is the name views show: empty for the primary repository.
func (s *Service) repositoryName(ctx context.Context, id *int64) (string, error) {
	if id == nil {
		return "", nil
	}
	r, err := s.store.GetRepository(ctx, *id)
	if err != nil {
		return "", fmt.Errorf("get repository %d: %w", *id, err)
	}
	if r.Primary {
		return "", nil
	}
	return r.Name, nil
}

// setRepository moves m, called what in errors, to the named repository. It
// returns store.ErrConflict once m has git history, unless m is already there.
func (s *Service) setRepository(ctx context.Context, m *domain.Milestone, name, what string) error {
	to, err := s.repositoryRef(ctx, name)
	if err != nil {
		return err
	}
	fromName, err := s.repositoryName(ctx, m.RepositoryID)
	if err != nil {
		return err
	}
	toName, err := s.repositoryName(ctx, to)
	if err != nil || fromName == toName {
		return err
	}
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{ProjectID: s.projectID, MilestoneID: m.ID})
	if err != nil {
		return err
	}
	committed := slices.ContainsFunc(tasks, func(t domain.Task) bool { return t.Commit != "" })
	if committed || m.Git != (domain.MilestoneGit{}) || !m.PullRequest.IsZero() {
		return fmt.Errorf("%w: %s has a recorded branch, commit or pull request, so its repository cannot change", store.ErrConflict, what)
	}
	m.RepositoryID = to
	return nil
}

// fillOneOff sets what a one-off's view takes from its hidden initiative and
// milestone; it does nothing for another task's view.
func (s *Service) fillOneOff(ctx context.Context, v *TaskView, t domain.Task) error {
	if !v.OneOff {
		return nil
	}
	m, err := s.store.GetMilestone(ctx, t.MilestoneID)
	if err != nil {
		return err
	}
	if v.Repository, err = s.repositoryName(ctx, m.RepositoryID); err != nil {
		return err
	}
	src, err := s.store.GetInitiativeSource(ctx, m.InitiativeID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	sv := sourceView(src)
	v.Source = &sv
	return nil
}
