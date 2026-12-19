package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
)

// RecordMilestonePullRequest replaces a milestone's recorded pull request. Like
// RecordMilestoneGit it neither reindexes nor changes updated_at; only the
// pull request commands call it.
func (s *Service) RecordMilestonePullRequest(ctx context.Context, milestoneID int64, rec domain.PullRequestRecord) error {
	rec.Provider = strings.TrimSpace(rec.Provider)
	rec.Namespace = strings.TrimSpace(rec.Namespace)
	rec.Repository = strings.TrimSpace(rec.Repository)
	for _, f := range []struct{ name, value string }{
		{"provider", rec.Provider},
		{"namespace", rec.Namespace},
		{"repository", rec.Repository},
	} {
		if err := domain.RequireText(f.name, f.value); err != nil {
			return err
		}
	}
	if rec.Number < 1 {
		return fmt.Errorf("%w: number must be at least 1", domain.ErrInvalid)
	}
	return s.InTx(ctx, func(tx *Service) error {
		if _, _, err := tx.ownMilestone(ctx, milestoneID); err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindMilestone, milestoneID); err != nil {
			return err
		}
		return tx.store.SetMilestonePullRequest(ctx, milestoneID, rec)
	})
}

// ClearMilestonePullRequest removes a milestone's recorded pull request and
// returns it; the record is zero, and nothing is written, when none was
// recorded.
func (s *Service) ClearMilestonePullRequest(ctx context.Context, milestoneID int64) (domain.PullRequestRecord, error) {
	var removed domain.PullRequestRecord
	err := s.InTx(ctx, func(tx *Service) error {
		m, _, err := tx.ownMilestone(ctx, milestoneID)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindMilestone, milestoneID); err != nil {
			return err
		}
		removed = m.PullRequest
		if removed.IsZero() {
			return nil
		}
		return tx.store.SetMilestonePullRequest(ctx, milestoneID, domain.PullRequestRecord{})
	})
	if err != nil {
		return domain.PullRequestRecord{}, err
	}
	return removed, nil
}
