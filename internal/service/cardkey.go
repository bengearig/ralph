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
// milestone's. It returns "" without a provider, a record or a key, and never
// calls the provider; callers treat an error as an empty key.
func (s *Service) CardKey(ctx context.Context, kind domain.Kind, id int64) (string, error) {
	if s.cardProvider == "" {
		return "", nil
	}
	key, err := s.recordedKey(ctx, kind, id)
	if err != nil || key != "" || kind != domain.KindTask {
		return key, err
	}
	t, err := s.store.GetTask(ctx, id)
	if err != nil {
		return "", fmt.Errorf("get %s: %w", domain.FormatID(kind, id), err)
	}
	return s.recordedKey(ctx, domain.KindMilestone, t.MilestoneID)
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
