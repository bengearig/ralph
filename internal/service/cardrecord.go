package service

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// CardRecordView is one provider's card record of a resource, as last stored.
type CardRecordView struct {
	ResourceID  string `json:"resource_id"`
	Kind        string `json:"kind"`
	Provider    string `json:"provider"`
	Key         string `json:"key"`
	URL         string `json:"url"`
	ParentKey   string `json:"parent_key,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	AttemptedAt string `json:"attempted_at,omitempty"`
	SyncedAt    string `json:"synced_at,omitempty"`
}

// ListCardRecords returns the project's card records of every provider, those of
// one kind unless kind is empty. Records of resources that no longer exist, and
// of the hidden parents of one-offs, are left out. A kind that has no card is an
// error wrapping domain.ErrInvalid.
func (s *Service) ListCardRecords(ctx context.Context, kind domain.Kind) ([]CardRecordView, error) {
	switch kind {
	case "", domain.KindInitiative, domain.KindMilestone, domain.KindTask:
	default:
		return nil, errNoCard(kind)
	}
	hidden, err := s.store.ListInitiatives(ctx, store.InitiativeFilter{ProjectID: s.projectID, Implicit: store.ImplicitOnly})
	if err != nil {
		return nil, err
	}
	hiddenInitiatives := make(map[int64]bool, len(hidden))
	for _, i := range hidden {
		hiddenInitiatives[i.ID] = true
	}
	hiddenMilestones, err := s.oneOffMilestones(ctx)
	if err != nil {
		return nil, err
	}
	return s.cardRecords(ctx, func(r taskmanager.Record) bool {
		switch {
		case kind != "" && r.Kind != kind:
			return false
		case r.Kind == domain.KindInitiative:
			return !hiddenInitiatives[r.EntityID]
		case r.Kind == domain.KindMilestone:
			return !hiddenMilestones[r.EntityID]
		}
		return true
	})
}

// ResourceCardRecords returns the card records of one initiative, milestone or
// task, one for each provider that has one. It returns store.ErrNotFound when
// the resource is not in the service's project.
func (s *Service) ResourceCardRecords(ctx context.Context, kind domain.Kind, id int64) ([]CardRecordView, error) {
	var err error
	switch kind {
	case domain.KindInitiative:
		_, err = s.ownInitiative(ctx, id)
	case domain.KindMilestone:
		_, _, err = s.ownMilestone(ctx, id)
	case domain.KindTask:
		_, _, _, err = s.ownTask(ctx, id)
	default:
		err = errNoCard(kind)
	}
	if err != nil {
		return nil, err
	}
	return s.cardRecords(ctx, func(r taskmanager.Record) bool { return r.Kind == kind && r.EntityID == id })
}

func errNoCard(kind domain.Kind) error {
	return fmt.Errorf("%w: a %s has no card", domain.ErrInvalid, kind)
}

// cardRecords returns the project's records that keep accepts, never nil.
func (s *Service) cardRecords(ctx context.Context, keep func(taskmanager.Record) bool) ([]CardRecordView, error) {
	records, err := s.store.ListProjectCards(ctx, s.projectID)
	if err != nil {
		return nil, fmt.Errorf("list card records: %w", err)
	}
	views := []CardRecordView{}
	for _, r := range records {
		if !keep(r) {
			continue
		}
		views = append(views, CardRecordView{
			ResourceID:  domain.FormatID(r.Kind, r.EntityID),
			Kind:        string(r.Kind),
			Provider:    r.Provider,
			Key:         r.Key,
			URL:         r.URL,
			ParentKey:   r.ParentKey,
			LastError:   r.LastError,
			AttemptedAt: tsIfSet(r.AttemptedAt),
			SyncedAt:    tsIfSet(r.SyncedAt),
		})
	}
	return views, nil
}
