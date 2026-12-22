package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

// record appends an event for the resource to the outbox. It must be called
// from a Service bound to a transaction, so the event commits with the change.
func (s *Service) record(ctx context.Context, typ event.Type, kind domain.Kind, id int64, resource any, change event.Change) error {
	if !s.inTx {
		return errors.New("record an event: service is not bound to a transaction")
	}
	if typ.Kind() != kind {
		return fmt.Errorf("record an event: %s is not an event of a %s", typ, kind)
	}
	if implicitResource(resource) {
		return nil
	}
	payload, err := event.EncodePayload(s.withShownSlug(resource), change)
	if err != nil {
		return err
	}
	return s.store.AppendEvent(ctx, &event.Event{
		ProjectID:  s.projectID,
		Type:       typ,
		Version:    event.Version(typ),
		Kind:       kind,
		ResourceID: id,
		Payload:    payload,
		ActorID:    s.actor.ID,
	})
}

// implicitResource reports whether the resource is the view of an implicit
// initiative or milestone, which record no events.
func implicitResource(resource any) bool {
	switch v := resource.(type) {
	case InitiativeView:
		return v.Implicit
	case MilestoneView:
		return v.Implicit
	}
	return false
}

// withShownSlug replaces a placeholder slug in the view.
func (s *Service) withShownSlug(resource any) any {
	switch v := resource.(type) {
	case InitiativeView:
		if slug, ok := s.shownSlugs[v.Slug]; ok {
			v.Slug = slug
		}
		return v
	case MilestoneView:
		if slug, ok := s.shownSlugs[v.Slug]; ok {
			v.Slug = slug
		}
		return v
	case DocumentView:
		if slug, ok := s.shownSlugs[v.Slug]; ok {
			v.Slug = slug
		}
		return v
	}
	return resource
}

// renamed returns the change for a title edit: the old title when it differs.
func renamed(before, after string) event.Change {
	if before == after {
		return event.Change{}
	}
	return event.Change{PreviousTitle: before}
}

// derivedStatus returns the milestone's status derived from its tasks.
func (s *Service) derivedStatus(ctx context.Context, milestoneID int64) (string, error) {
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{ProjectID: s.projectID, MilestoneID: milestoneID})
	if err != nil {
		return "", err
	}
	return domain.MilestoneStatus(tasks), nil
}

// recordMilestoneStatus records milestone.status_changed when the milestone's
// derived status is no longer from.
func (s *Service) recordMilestoneStatus(ctx context.Context, milestoneID int64, from string) error {
	to, err := s.derivedStatus(ctx, milestoneID)
	if err != nil || to == from {
		return err
	}
	m, parent, err := s.loadMilestone(ctx, milestoneID)
	if err != nil {
		return err
	}
	view, err := s.milestoneViewOf(ctx, m, false, parent.Implicit)
	if err != nil {
		return err
	}
	return s.record(ctx, event.MilestoneStatusChanged, domain.KindMilestone, milestoneID, view, event.Change{From: from, To: to})
}

// recordOneOffTask records the event for the single task of a one-off's
// milestone, its view built as for any one-off.
func (s *Service) recordOneOffTask(ctx context.Context, typ event.Type, milestoneID int64) error {
	return s.recordOneOffTaskIn(ctx, typ, store.TaskFilter{MilestoneID: milestoneID})
}

// recordOneOffSource records task.updated for the one-off held by the hidden
// initiative.
func (s *Service) recordOneOffSource(ctx context.Context, initiativeID int64) error {
	return s.recordOneOffTaskIn(ctx, event.TaskUpdated, store.TaskFilter{InitiativeID: initiativeID})
}

func (s *Service) recordOneOffTaskIn(ctx context.Context, typ event.Type, f store.TaskFilter) error {
	f.ProjectID = s.projectID
	f.Implicit = store.ImplicitOnly
	tasks, err := s.store.ListTasks(ctx, f)
	if err != nil {
		return err
	}
	if len(tasks) != 1 {
		return fmt.Errorf("record an event: a one-off has %d tasks, want 1", len(tasks))
	}
	t := tasks[0]
	view := taskView(t, nil, false, true)
	if view.Source, err = s.oneOffSource(ctx, t, true); err != nil {
		return err
	}
	return s.record(ctx, typ, domain.KindTask, t.ID, view, event.Change{})
}
