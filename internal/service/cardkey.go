package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

// CardKey returns the key of the resource's card at the configured provider,
// read from ralph's own records. A task without a key of its own gets its
// milestone's. It returns "" without a provider, a record or a key, and for a
// kind that has no card, and never calls the provider; callers treat an error
// as an empty key. With a provider, a resource of another project is
// store.ErrNotFound.
func (s *Service) CardKey(ctx context.Context, kind domain.Kind, id int64) (string, error) {
	if s.cardProvider == "" {
		return "", nil
	}
	var task domain.Task
	var err error
	switch kind {
	case domain.KindInitiative:
		_, err = s.loadInitiative(ctx, id)
	case domain.KindMilestone:
		_, _, err = s.loadMilestone(ctx, id)
	case domain.KindTask:
		task, _, _, err = s.ownTask(ctx, id)
	default:
		return "", nil
	}
	if err != nil {
		return "", err
	}
	key, err := s.recordedKey(ctx, kind, id)
	if err != nil || key != "" || kind != domain.KindTask {
		return key, err
	}
	return s.recordedKey(ctx, domain.KindMilestone, task.MilestoneID)
}

func (s *Service) recordedKey(ctx context.Context, kind domain.Kind, id int64) (string, error) {
	rec, err := s.store.GetCard(ctx, kind, id, s.cardProvider)
	switch {
	case err == nil:
		return rec.Key, nil
	case errors.Is(err, store.ErrNotFound):
		return "", nil
	}
	return "", fmt.Errorf("get card record of %s: %w", domain.FormatID(kind, id), err)
}
