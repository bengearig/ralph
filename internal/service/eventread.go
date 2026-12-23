package service

import (
	"context"
	"fmt"
	"slices"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
)

// ListEvents returns the project's events that pass the filter, oldest first. A
// filter on an unknown type, or on a kind no event is about, is an error
// wrapping domain.ErrInvalid.
func (s *Service) ListEvents(ctx context.Context, f event.Filter) ([]EventView, error) {
	for _, t := range f.Types {
		if !t.Valid() {
			return nil, fmt.Errorf("%w: unknown event type %q", domain.ErrInvalid, t)
		}
	}
	if f.Kind != "" && !slices.Contains(domain.Kinds(), f.Kind) {
		return nil, fmt.Errorf("%w: no event is about a %s", domain.ErrInvalid, f.Kind)
	}
	events, err := s.store.ListEvents(ctx, s.projectID, f)
	if err != nil {
		return nil, err
	}
	views := make([]EventView, len(events))
	for i, e := range events {
		views[i] = eventView(e)
	}
	return views, nil
}

// GetEvent returns one of the project's events.
func (s *Service) GetEvent(ctx context.Context, id int64) (EventView, error) {
	e, err := s.store.GetEvent(ctx, s.projectID, id)
	if err != nil {
		return EventView{}, asMissing(err, "event", id)
	}
	return eventView(e), nil
}

func eventView(e event.Event) EventView {
	return EventView{
		ID:         e.ID,
		Type:       string(e.Type),
		Version:    e.Version,
		Kind:       string(e.Kind),
		ResourceID: domain.FormatID(e.Kind, e.ResourceID),
		Payload:    e.Payload,
		Actor:      e.Actor,
		CreatedAt:  ts(e.CreatedAt),
	}
}
