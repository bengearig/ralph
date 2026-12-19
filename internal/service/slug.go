package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const maxSlugAttempts = 100

// createWithSlug calls create with the requested slug, or with slugs derived
// from title (suffixed -2, -3, … on conflict) when none was requested. The
// fallback replaces a title that yields no slug.
func createWithSlug(requested, title, fallback string, create func(slug string) error) error {
	if requested != "" {
		if err := domain.ValidateSlug(requested); err != nil {
			return err
		}
		return create(requested)
	}
	base := domain.Slugify(title)
	if base == "" {
		base = fallback
	}
	for n := 1; n <= maxSlugAttempts; n++ {
		slug := base
		if n > 1 {
			slug = fmt.Sprintf("%s-%d", base, n)
		}
		err := create(slug)
		if !errors.Is(err, store.ErrConflict) {
			return err
		}
	}
	return fmt.Errorf("%w: could not find a free slug for %q", store.ErrConflict, title)
}

// nextMilestonePosition is one more than the highest position among the
// initiative's milestones.
func (s *Service) nextMilestonePosition(ctx context.Context, initiativeID int64) (int, error) {
	ms, err := s.store.ListMilestones(ctx, store.MilestoneFilter{ProjectID: s.projectID, InitiativeID: initiativeID})
	if err != nil {
		return 0, err
	}
	highest := 0
	for _, m := range ms {
		highest = max(highest, m.Position)
	}
	return highest + 1, nil
}

// nextTaskPosition is one more than the highest position among the
// milestone's tasks.
func (s *Service) nextTaskPosition(ctx context.Context, milestoneID int64) (int, error) {
	ts, err := s.store.ListTasks(ctx, store.TaskFilter{ProjectID: s.projectID, MilestoneID: milestoneID})
	if err != nil {
		return 0, err
	}
	highest := 0
	for _, t := range ts {
		highest = max(highest, t.Position)
	}
	return highest + 1, nil
}
