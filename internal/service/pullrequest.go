package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/pr"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// RecordMilestonePullRequest replaces the recorded pull request of a milestone
// of any work, a one-off's hidden one included. Like RecordMilestoneGit it
// neither reindexes nor changes updated_at; only the pull request commands call
// it. Recording the same one again does nothing.
func (s *Service) RecordMilestonePullRequest(ctx context.Context, milestoneID int64, rec domain.PullRequestRecord) error {
	rec, err := cleanPullRequest(rec)
	if err != nil {
		return err
	}
	return s.WithImplicit().InTx(ctx, func(tx *Service) error {
		m, _, err := tx.ownMilestone(ctx, milestoneID)
		if err != nil {
			return err
		}
		if err := tx.requireWritable(ctx, domain.KindMilestone, milestoneID); err != nil {
			return err
		}
		if m.PullRequest == rec {
			return nil
		}
		if err := tx.store.SetMilestonePullRequest(ctx, milestoneID, rec); err != nil {
			return err
		}
		return tx.recordPullRequest(ctx, event.PullRequestRecorded, milestoneID)
	})
}

// cleanPullRequest trims a record to be stored and checks it is complete.
func cleanPullRequest(rec domain.PullRequestRecord) (domain.PullRequestRecord, error) {
	rec.Provider = strings.TrimSpace(rec.Provider)
	rec.Namespace = strings.TrimSpace(rec.Namespace)
	rec.Repository = strings.TrimSpace(rec.Repository)
	for _, f := range []struct{ name, value string }{
		{"provider", rec.Provider},
		{"namespace", rec.Namespace},
		{"repository", rec.Repository},
	} {
		if err := domain.RequireText(f.name, f.value); err != nil {
			return domain.PullRequestRecord{}, err
		}
	}
	if rec.Number < 1 {
		return domain.PullRequestRecord{}, fmt.Errorf("%w: number must be at least 1", domain.ErrInvalid)
	}
	return rec, nil
}

// ClearMilestonePullRequest removes a milestone's recorded pull request and
// returns it; the record is zero, and nothing is written, when none was
// recorded.
func (s *Service) ClearMilestonePullRequest(ctx context.Context, milestoneID int64) (domain.PullRequestRecord, error) {
	var removed domain.PullRequestRecord
	err := s.WithImplicit().InTx(ctx, func(tx *Service) error {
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
		if err := tx.store.SetMilestonePullRequest(ctx, milestoneID, domain.PullRequestRecord{}); err != nil {
			return err
		}
		return tx.recordPullRequest(ctx, event.PullRequestCleared, milestoneID)
	})
	if err != nil {
		return domain.PullRequestRecord{}, err
	}
	return removed, nil
}

// RecordMilestoneMerged records when a milestone, a one-off's hidden one
// included, merged into the base branch, and the milestone.merged event, or
// task.merged for a one-off. It reports false, writing nothing, when the
// milestone is already recorded as merged; the first time stands.
func (s *Service) RecordMilestoneMerged(ctx context.Context, milestoneID int64, at time.Time) (bool, error) {
	recorded := false
	err := s.WithImplicit().InTx(ctx, func(tx *Service) error {
		m, _, err := tx.ownMilestone(ctx, milestoneID)
		if err != nil {
			return err
		}
		if !m.MergedAt.IsZero() {
			return nil
		}
		if err := tx.requireWritable(ctx, domain.KindMilestone, milestoneID); err != nil {
			return err
		}
		if err := tx.store.SetMilestoneMerged(ctx, milestoneID, at); err != nil {
			return err
		}
		if err := tx.recordMerged(ctx, milestoneID); err != nil {
			return err
		}
		recorded = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return recorded, nil
}

// recordMerged records milestone.merged, or task.merged for a one-off's
// milestone.
func (s *Service) recordMerged(ctx context.Context, milestoneID int64) error {
	_, parent, err := s.ownMilestone(ctx, milestoneID)
	if err != nil {
		return err
	}
	if parent.Implicit {
		return s.recordOneOffTask(ctx, event.TaskMerged, milestoneID)
	}
	return s.recordPullRequest(ctx, event.MilestoneMerged, milestoneID)
}

// recordPullRequest records the event with the milestone as it is now. For a
// one-off's milestone it records task.updated for the task instead.
func (s *Service) recordPullRequest(ctx context.Context, typ event.Type, milestoneID int64) error {
	m, parent, err := s.ownMilestone(ctx, milestoneID)
	if err != nil {
		return err
	}
	if parent.Implicit {
		return s.recordOneOffTask(ctx, event.TaskUpdated, milestoneID)
	}
	view, err := s.milestoneViewOf(ctx, m, false, parent.Implicit)
	if err != nil {
		return err
	}
	return s.record(ctx, typ, domain.KindMilestone, milestoneID, view, event.Change{})
}

// PullRequestLink returns the link to show on a milestone's card for its
// recorded pull request, or false when none is recorded.
func (s *Service) PullRequestLink(ctx context.Context, milestoneID int64) (taskmanager.PullRequestLink, bool, error) {
	m, _, err := s.ownMilestone(ctx, milestoneID)
	if err != nil {
		return taskmanager.PullRequestLink{}, false, err
	}
	r := m.PullRequest
	if r.IsZero() {
		return taskmanager.PullRequestLink{}, false, nil
	}
	url, ok := pr.Link(r.Provider, r.Namespace, r.Repository, r.Number)
	if !ok {
		return taskmanager.PullRequestLink{}, false, fmt.Errorf("%w: pull request provider %q is not registered", domain.ErrInvalid, r.Provider)
	}
	ref := fmt.Sprintf("%s#%d", r.Repository, r.Number)
	return taskmanager.PullRequestLink{
		ID:    fmt.Sprintf("%s:%s/%s", r.Provider, r.Namespace, ref),
		Title: "Pull request " + ref,
		URL:   url,
	}, true, nil
}
