package service

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

// MilestoneInput is the input of CreateMilestone. An empty Slug is derived
// from the title; Position 0 places the milestone last in its initiative; an
// empty Repository is the primary repository.
type MilestoneInput struct {
	InitiativeID             int64
	Title, Slug, Description string
	Repository               string
	Position                 int
	DependsOn                []int64
}

// MilestonePatch changes the fields that are set. A nil DependsOn leaves the
// dependencies; an empty non-nil slice clears them. An empty Repository returns
// the milestone to the primary repository.
type MilestonePatch struct {
	Title, Description *string
	Repository         *string
	Position           *int
	DependsOn          *[]int64
}

// CreateMilestone creates a milestone and its dependencies in one
// transaction. It returns ErrArchived when the initiative is archived and an
// error wrapping domain.ErrInvalid for a blank title, a negative position, an
// unknown repository or invalid dependencies.
func (s *Service) CreateMilestone(ctx context.Context, in MilestoneInput) (MilestoneView, error) {
	if err := s.loopScope.Refuse("a milestone"); err != nil {
		return MilestoneView{}, err
	}
	if err := domain.RequireText("title", in.Title); err != nil {
		return MilestoneView{}, err
	}
	if in.Position < 0 {
		return MilestoneView{}, fmt.Errorf("%w: position must not be negative", domain.ErrInvalid)
	}
	if in.InitiativeID == 0 {
		return MilestoneView{}, fmt.Errorf("%w: a milestone needs an initiative", domain.ErrInvalid)
	}
	var view MilestoneView
	err := s.InTx(ctx, func(tx *Service) error {
		parent, err := tx.ownInitiative(ctx, in.InitiativeID)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindInitiative, in.InitiativeID); err != nil {
			return err
		}
		pos := in.Position
		if pos == 0 {
			next, err := tx.nextMilestonePosition(ctx, in.InitiativeID)
			if err != nil {
				return err
			}
			pos = next
		}
		repo, err := tx.repositoryRef(ctx, in.Repository)
		if err != nil {
			return err
		}
		m := domain.Milestone{
			InitiativeID: in.InitiativeID,
			RepositoryID: repo,
			Title:        strings.TrimSpace(in.Title),
			Description:  strings.TrimSpace(in.Description),
			Position:     pos,
		}
		if err := tx.insertMilestone(ctx, &m, in.Slug, parent.Implicit); err != nil {
			return err
		}
		if len(in.DependsOn) > 0 {
			if err := tx.setDependencies(ctx, m.ID, in.DependsOn); err != nil {
				return err
			}
		}
		view, err = tx.milestoneViewOf(ctx, m, false, parent.Implicit)
		if err != nil {
			return err
		}
		return tx.record(ctx, event.MilestoneCreated, domain.KindMilestone, m.ID, view, event.Change{})
	})
	return view, err
}

// insertMilestone stores m under slug, or one derived from its title when
// empty, and indexes it unless implicit. The caller records it once its
// dependencies are set.
func (s *Service) insertMilestone(ctx context.Context, m *domain.Milestone, slug string, implicit bool) error {
	err := createWithSlug(slug, m.Title, "milestone", func(slug string) error {
		m.Slug = slug
		return s.store.CreateMilestone(ctx, m)
	})
	if err != nil || implicit {
		return err
	}
	return s.chunk(ctx, milestoneItem(*m))
}

// GetMilestone returns the milestone, or store.ErrNotFound when it is not in
// the service's project.
func (s *Service) GetMilestone(ctx context.Context, id int64) (MilestoneView, error) {
	m, i, err := s.ownMilestone(ctx, id)
	if err != nil {
		return MilestoneView{}, err
	}
	v, err := s.milestoneViewOf(ctx, m, !i.ArchivedAt.IsZero(), i.Implicit)
	if err != nil {
		return MilestoneView{}, err
	}
	if v.Card, err = s.newCardReader(false).view(ctx, domain.KindMilestone, id); err != nil {
		return MilestoneView{}, err
	}
	if !i.Implicit {
		if v.OriginIDs, err = s.originIDs(ctx, domain.KindMilestone, id); err != nil {
			return MilestoneView{}, err
		}
	}
	return v, nil
}

// ListMilestones returns milestones ordered by initiative, position, then ID.
// An initiativeID of 0 means every initiative of the project; milestones of
// archived initiatives are listed only with opts.IncludeArchived.
func (s *Service) ListMilestones(ctx context.Context, initiativeID int64, opts ListOptions) ([]MilestoneView, error) {
	if initiativeID != 0 {
		if _, err := s.ownInitiative(ctx, initiativeID); err != nil {
			return nil, err
		}
	}
	ms, err := s.store.ListMilestones(ctx, store.MilestoneFilter{
		ProjectID:       s.projectID,
		InitiativeID:    initiativeID,
		ExcludeArchived: !opts.IncludeArchived,
		Implicit:        s.implicitMode(),
	})
	if err != nil {
		return nil, err
	}
	is, err := s.store.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: s.projectID})
	if err != nil {
		return nil, err
	}
	archived := map[int64]bool{}
	implicit := map[int64]bool{}
	for _, i := range is {
		archived[i.ID] = !i.ArchivedAt.IsZero()
		implicit[i.ID] = i.Implicit
	}
	deps, err := s.store.ListMilestoneDependencies(ctx, s.projectID, initiativeID)
	if err != nil {
		return nil, err
	}
	views := make([]MilestoneView, 0, len(ms))
	cards := s.newCardReader(true)
	for _, m := range ms {
		tasks, err := s.store.ListTasks(ctx, store.TaskFilter{ProjectID: s.projectID, MilestoneID: m.ID})
		if err != nil {
			return nil, err
		}
		v := milestoneView(m, tasks, archived[m.InitiativeID], implicit[m.InitiativeID])
		if v.Repository, err = s.repositoryName(ctx, m.RepositoryID); err != nil {
			return nil, err
		}
		v.DependsOn = formatDependsOn(deps[m.ID])
		if v.Card, err = cards.view(ctx, domain.KindMilestone, m.ID); err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, nil
}

// UpdateMilestone applies the patch and replaces the dependencies, when set,
// in one transaction. It returns ErrArchived when the initiative is archived
// and an error wrapping domain.ErrInvalid for a blank title, a position below
// 1, an unknown repository or invalid dependencies. Moving a milestone with git
// history to another repository is store.ErrConflict. A patch that changes
// nothing records no event.
func (s *Service) UpdateMilestone(ctx context.Context, id int64, p MilestonePatch) (MilestoneView, error) {
	var view MilestoneView
	err := s.InTx(ctx, func(tx *Service) error {
		m, parent, err := tx.ownMilestone(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindMilestone, id); err != nil {
			return err
		}
		before := m
		if p.Title != nil {
			if err := domain.RequireText("title", *p.Title); err != nil {
				return err
			}
			m.Title = strings.TrimSpace(*p.Title)
		}
		if p.Description != nil {
			m.Description = strings.TrimSpace(*p.Description)
		}
		if p.Position != nil {
			if *p.Position < 1 {
				return fmt.Errorf("%w: position must be at least 1", domain.ErrInvalid)
			}
			m.Position = *p.Position
		}
		if p.Repository != nil {
			if err := tx.setRepository(ctx, &m, *p.Repository, milestoneRef(id)); err != nil {
				return err
			}
		}
		dependenciesChanged := false
		if p.DependsOn != nil {
			if dependenciesChanged, err = tx.dependenciesDiffer(ctx, m, *p.DependsOn); err != nil {
				return err
			}
		}
		if m == before && !dependenciesChanged {
			view, err = tx.milestoneViewOf(ctx, m, false, parent.Implicit)
			return err
		}
		if err := tx.store.UpdateMilestone(ctx, &m); err != nil {
			return err
		}
		if !parent.Implicit {
			if err := tx.chunk(ctx, milestoneItem(m)); err != nil {
				return err
			}
		}
		if dependenciesChanged {
			if err := tx.setDependencies(ctx, id, *p.DependsOn); err != nil {
				return err
			}
		}
		view, err = tx.milestoneViewOf(ctx, m, false, parent.Implicit)
		if err != nil {
			return err
		}
		return tx.record(ctx, event.MilestoneUpdated, domain.KindMilestone, id, view, renamed(before.Title, m.Title))
	})
	return view, err
}

// dependenciesDiffer validates dependsOn and reports whether it is another set
// than the stored one.
func (s *Service) dependenciesDiffer(ctx context.Context, m domain.Milestone, dependsOn []int64) (bool, error) {
	if err := s.validateDependencies(ctx, m.ID, dependsOn); err != nil {
		return false, err
	}
	stored, err := s.store.ListMilestoneDependencies(ctx, s.projectID, m.InitiativeID)
	if err != nil {
		return false, err
	}
	return !slices.Equal(slices.Sorted(slices.Values(dependsOn)), slices.Sorted(slices.Values(stored[m.ID]))), nil
}

// milestoneViewOf builds the view with the milestone's tasks and dependencies.
func (s *Service) milestoneViewOf(ctx context.Context, m domain.Milestone, archived, implicit bool) (MilestoneView, error) {
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{ProjectID: s.projectID, MilestoneID: m.ID})
	if err != nil {
		return MilestoneView{}, err
	}
	deps, err := s.store.ListMilestoneDependencies(ctx, s.projectID, m.InitiativeID)
	if err != nil {
		return MilestoneView{}, err
	}
	v := milestoneView(m, tasks, archived, implicit)
	if v.Repository, err = s.repositoryName(ctx, m.RepositoryID); err != nil {
		return MilestoneView{}, err
	}
	v.DependsOn = formatDependsOn(deps[m.ID])
	return v, nil
}
