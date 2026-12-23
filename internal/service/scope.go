package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
)

// The own* methods load a row and return store.ErrNotFound when it belongs to
// another project, with the message of a missing row, so that a row's existence
// is never revealed.

func notFound(what string, id int64) error {
	return fmt.Errorf("%s %d: %w", what, id, store.ErrNotFound)
}

// asMissing replaces any store.ErrNotFound met on the way to a row, which may
// name one of its parents, with notFound for the row itself.
func asMissing(err error, what string, id int64) error {
	if errors.Is(err, store.ErrNotFound) {
		return notFound(what, id)
	}
	return err
}

// ownInitiative and ownMilestone also treat an implicit initiative, and its
// milestone, as not found unless s.implicitOK.
func (s *Service) ownInitiative(ctx context.Context, id int64) (domain.Initiative, error) {
	i, err := s.loadInitiative(ctx, id)
	if err != nil {
		return domain.Initiative{}, err
	}
	if i.Implicit && !s.implicitOK {
		return domain.Initiative{}, notFound("initiative", id)
	}
	return i, nil
}

func (s *Service) ownMilestone(ctx context.Context, id int64) (domain.Milestone, domain.Initiative, error) {
	m, i, err := s.loadMilestone(ctx, id)
	if err != nil {
		return domain.Milestone{}, domain.Initiative{}, err
	}
	if i.Implicit && !s.implicitOK {
		return domain.Milestone{}, domain.Initiative{}, notFound("milestone", id)
	}
	return m, i, nil
}

// loadInitiative and loadMilestone check the project only, so they also load
// the implicit rows that a one-off task reaches through its milestone.
func (s *Service) loadInitiative(ctx context.Context, id int64) (domain.Initiative, error) {
	i, err := s.store.GetInitiative(ctx, id)
	if err != nil {
		return domain.Initiative{}, asMissing(err, "initiative", id)
	}
	if i.ProjectID != s.projectID {
		return domain.Initiative{}, notFound("initiative", id)
	}
	return i, nil
}

func (s *Service) loadMilestone(ctx context.Context, id int64) (domain.Milestone, domain.Initiative, error) {
	m, err := s.store.GetMilestone(ctx, id)
	if err != nil {
		return domain.Milestone{}, domain.Initiative{}, asMissing(err, "milestone", id)
	}
	i, err := s.loadInitiative(ctx, m.InitiativeID)
	if err != nil {
		return domain.Milestone{}, domain.Initiative{}, asMissing(err, "milestone", id)
	}
	return m, i, nil
}

// implicitMode is the filter for lists that leave out implicit initiatives.
func (s *Service) implicitMode() store.ImplicitMode {
	if s.implicitOK {
		return store.ImplicitAny
	}
	return store.ImplicitExclude
}

func (s *Service) ownTask(ctx context.Context, id int64) (domain.Task, domain.Milestone, domain.Initiative, error) {
	t, err := s.store.GetTask(ctx, id)
	if err != nil {
		return domain.Task{}, domain.Milestone{}, domain.Initiative{}, asMissing(err, "task", id)
	}
	m, i, err := s.loadMilestone(ctx, t.MilestoneID)
	if err != nil {
		return domain.Task{}, domain.Milestone{}, domain.Initiative{}, asMissing(err, "task", id)
	}
	return t, m, i, nil
}

func (s *Service) ownDocument(ctx context.Context, id int64) (domain.Document, error) {
	d, err := s.store.GetDocument(ctx, id)
	if err != nil {
		return domain.Document{}, asMissing(err, "document", id)
	}
	if d.ProjectID != s.projectID {
		return domain.Document{}, notFound("document", id)
	}
	return d, nil
}

func (s *Service) ownNote(ctx context.Context, id int64) (domain.TaskNote, domain.Task, error) {
	n, err := s.store.GetTaskNote(ctx, id)
	if err != nil {
		return domain.TaskNote{}, domain.Task{}, asMissing(err, "task note", id)
	}
	t, _, _, err := s.ownTask(ctx, n.TaskID)
	if err != nil {
		return domain.TaskNote{}, domain.Task{}, asMissing(err, "task note", id)
	}
	return n, t, nil
}

// requireWritable returns ErrArchived when the row is archived or sits under
// an archived initiative. A document is also refused when it is archived
// itself.
func (s *Service) requireWritable(ctx context.Context, kind domain.Kind, id int64) error {
	switch kind {
	case domain.KindInitiative:
		return s.initiativeWritable(ctx, id)
	case domain.KindMilestone:
		m, err := s.store.GetMilestone(ctx, id)
		if err != nil {
			return err
		}
		return s.initiativeWritable(ctx, m.InitiativeID)
	case domain.KindTask:
		t, err := s.store.GetTask(ctx, id)
		if err != nil {
			return err
		}
		return s.requireWritable(ctx, domain.KindMilestone, t.MilestoneID)
	case domain.KindNote:
		n, err := s.store.GetTaskNote(ctx, id)
		if err != nil {
			return err
		}
		return s.requireWritable(ctx, domain.KindTask, n.TaskID)
	case domain.KindDocument:
		d, err := s.store.GetDocument(ctx, id)
		if err != nil {
			return err
		}
		if !d.ArchivedAt.IsZero() {
			what := domain.FormatID(domain.KindDocument, d.ID)
			return &archivedError{fmt.Sprintf("%s is archived; unarchive it first (%s doc unarchive %s)", what, names.Binary, what)}
		}
		if d.InitiativeID != nil {
			return s.initiativeWritable(ctx, *d.InitiativeID)
		}
		return nil
	}
	return fmt.Errorf("%w: cannot check whether a %s is archived", domain.ErrInvalid, kind)
}

func (s *Service) initiativeWritable(ctx context.Context, id int64) error {
	i, err := s.store.GetInitiative(ctx, id)
	if err != nil {
		return err
	}
	if !i.ArchivedAt.IsZero() {
		what := domain.FormatID(domain.KindInitiative, id)
		return &archivedError{fmt.Sprintf("%s is archived; unarchive it first (%s initiative unarchive %s)", what, names.Binary, what)}
	}
	return nil
}

// ProjectWritable returns an error wrapping ErrArchived when the project is
// archived.
func ProjectWritable(p domain.Project) error {
	if p.ArchivedAt.IsZero() {
		return nil
	}
	return &archivedError{fmt.Sprintf("project %q is archived; an admin must unarchive it first (%s server project unarchive %s)",
		p.Slug, names.Binary, p.Slug)}
}

// CheckProjectWritable returns an error wrapping ErrArchived when the project
// is archived, so callers can fail before changing anything that InTx does not
// cover.
func (s *Service) CheckProjectWritable(ctx context.Context) error {
	p, err := s.store.GetProject(ctx, s.projectID)
	if err != nil {
		return err
	}
	return ProjectWritable(p)
}

// CheckInitiativeWritable returns an error wrapping ErrArchived when the
// initiative or its project is archived, so callers can fail before a
// multi-step write.
func (s *Service) CheckInitiativeWritable(ctx context.Context, id int64) error {
	if _, err := s.ownInitiative(ctx, id); err != nil {
		return err
	}
	if err := s.CheckProjectWritable(ctx); err != nil {
		return err
	}
	return s.requireWritable(ctx, domain.KindInitiative, id)
}

// CheckMilestoneWritable returns an error wrapping ErrArchived when the
// milestone's initiative or the project is archived.
func (s *Service) CheckMilestoneWritable(ctx context.Context, id int64) error {
	if _, _, err := s.ownMilestone(ctx, id); err != nil {
		return err
	}
	if err := s.CheckProjectWritable(ctx); err != nil {
		return err
	}
	return s.requireWritable(ctx, domain.KindMilestone, id)
}
