package service

import (
	"context"
	"errors"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/search"
)

const indexFailedLimit = 100

// IndexStatusView is the state of the project's search index. Model is empty
// and Pending zero in keyword mode.
type IndexStatusView struct {
	Mode    string             `json:"mode"`
	Model   string             `json:"model"`
	Queued  int                `json:"queued"`
	Pending int                `json:"pending"`
	Failed  []IndexFailureView `json:"failed"`
}

// IndexFailureView is a queued resource whose last indexing attempt failed.
type IndexFailureView struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	Attempts      int    `json:"attempts"`
	LastError     string `json:"last_error"`
	QueuedAt      string `json:"queued_at"`
	NextAttemptAt string `json:"next_attempt_at"`
}

// IndexStatus reports what is left to index, with the newest failures.
func (s *Service) IndexStatus(ctx context.Context) (IndexStatusView, error) {
	if s.index == nil {
		return IndexStatusView{}, errors.New("search index is not configured")
	}
	view := IndexStatusView{Mode: search.ModeKeyword}
	var err error
	if s.index.Embedder != nil {
		view.Mode, view.Model = search.ModeVector, s.index.Model()
		if view.Pending, err = s.store.CountStaleChunks(ctx, s.projectID, view.Model); err != nil {
			return IndexStatusView{}, err
		}
	}
	if view.Queued, err = s.store.CountIndexQueue(ctx, s.projectID); err != nil {
		return IndexStatusView{}, err
	}
	failed, err := s.store.ListIndexItems(ctx, s.projectID, true, indexFailedLimit)
	if err != nil {
		return IndexStatusView{}, err
	}
	view.Failed = make([]IndexFailureView, 0, len(failed))
	for _, it := range failed {
		view.Failed = append(view.Failed, IndexFailureView{
			ID:            domain.FormatID(it.Owner.Kind, it.Owner.ID),
			Kind:          string(it.Owner.Kind),
			Attempts:      it.Attempts,
			LastError:     it.LastError,
			QueuedAt:      ts(it.QueuedAt),
			NextAttemptAt: ts(it.NextAttemptAt),
		})
	}
	return view, nil
}
