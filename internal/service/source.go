package service

import (
	"context"
	"errors"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

func sourceView(src domain.InitiativeSource) SourceView {
	return SourceView{
		Provider:       src.Provider,
		Namespace:      src.Namespace,
		Repository:     src.Repository,
		Number:         src.IssueNumber,
		URL:            src.URL,
		Revision:       src.Revision,
		CheckedAt:      src.CheckedAt,
		DriftFlaggedAt: src.DriftFlaggedAt,
		Drift:          src.DriftFlagged(),
	}
}

// GetSource returns the initiative's source link and true, or false when it
// has none. It returns store.ErrNotFound when the initiative is not in the
// service's project.
func (s *Service) GetSource(ctx context.Context, initiativeID int64) (SourceView, bool, error) {
	if _, err := s.ownInitiative(ctx, initiativeID); err != nil {
		return SourceView{}, false, err
	}
	src, err := s.store.GetInitiativeSource(ctx, initiativeID)
	if errors.Is(err, store.ErrNotFound) {
		return SourceView{}, false, nil
	}
	if err != nil {
		return SourceView{}, false, err
	}
	return sourceView(src), true, nil
}

// createSource links the initiative to its source and records
// initiative.source_linked. It must run in a transaction.
func (s *Service) createSource(ctx context.Context, in domain.InitiativeSource) (domain.InitiativeSource, error) {
	if err := s.store.CreateInitiativeSource(ctx, &in); err != nil {
		return domain.InitiativeSource{}, err
	}
	if err := s.record(ctx, event.InitiativeSourceLinked, domain.KindInitiative, in.InitiativeID, sourceView(in), event.Change{}); err != nil {
		return domain.InitiativeSource{}, err
	}
	return in, nil
}

// saveSource writes the source link and records initiative.source_updated. It
// must run in a transaction.
func (s *Service) saveSource(ctx context.Context, src domain.InitiativeSource) (domain.InitiativeSource, error) {
	if err := s.store.UpdateInitiativeSource(ctx, &src); err != nil {
		return domain.InitiativeSource{}, err
	}
	if err := s.record(ctx, event.InitiativeSourceUpdated, domain.KindInitiative, src.InitiativeID, sourceView(src), event.Change{}); err != nil {
		return domain.InitiativeSource{}, err
	}
	return src, nil
}
