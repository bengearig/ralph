package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

// InitiativeOf returns the initiative an event belongs to: the resource of an
// initiative event, the owner of a milestone, the owner of a task's
// milestone. When the resource or its parent is gone it follows the
// references in the event's payload, and it reports false when the
// initiative is gone too or the event is not about the plan. It never writes.
func (s *Service) InitiativeOf(ctx context.Context, e event.Event) (int64, bool, error) {
	switch e.Type.Kind() {
	case domain.KindInitiative:
		return s.existingInitiative(ctx, e.ResourceID)
	case domain.KindMilestone:
		_, in, err := s.ownMilestone(ctx, e.ResourceID)
		if err == nil {
			return in.ID, true, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return 0, false, err
		}
		ref, err := payloadRef(e, func(r payloadResource) string { return r.InitiativeID }, domain.KindInitiative)
		if err != nil || ref == 0 {
			return 0, false, err
		}
		return s.existingInitiative(ctx, ref)
	case domain.KindTask:
		_, _, in, err := s.ownTask(ctx, e.ResourceID)
		if err == nil {
			return in.ID, true, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return 0, false, err
		}
		ref, err := payloadRef(e, func(r payloadResource) string { return r.MilestoneID }, domain.KindMilestone)
		if err != nil || ref == 0 {
			return 0, false, err
		}
		_, in, err = s.ownMilestone(ctx, ref)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return 0, false, nil
		case err != nil:
			return 0, false, err
		}
		return in.ID, true, nil
	}
	return 0, false, nil
}

func (s *Service) existingInitiative(ctx context.Context, id int64) (int64, bool, error) {
	_, err := s.ownInitiative(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return 0, false, nil
	case err != nil:
		return 0, false, err
	}
	return id, true, nil
}

type payloadResource struct {
	InitiativeID string `json:"initiative_id"`
	MilestoneID  string `json:"milestone_id"`
}

// payloadRef returns the ID of kind that pick selects from the event's
// resource view, or 0 when the view names none.
func payloadRef(e event.Event, pick func(payloadResource) string, kind domain.Kind) (int64, error) {
	p, err := event.DecodePayload(e.Version, e.Payload)
	if err != nil {
		return 0, fmt.Errorf("read %s payload: %w", e.Type, err)
	}
	var r payloadResource
	if err := json.Unmarshal(p.Resource, &r); err != nil {
		return 0, fmt.Errorf("read %s resource: %w", e.Type, err)
	}
	raw := pick(r)
	if raw == "" {
		return 0, nil
	}
	id, err := domain.ParseID(kind, raw)
	if err != nil {
		return 0, fmt.Errorf("read %s resource: %w", e.Type, err)
	}
	return id, nil
}
