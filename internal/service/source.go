package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/issuetracker"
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

// CreateInitiativeFromIssue creates an initiative from the issue, its brief
// the issue's text, and links it to the issue, in one transaction. An issue
// that already sources another initiative is accepted. A blank title is an
// error wrapping domain.ErrInvalid.
func (s *Service) CreateInitiativeFromIssue(ctx context.Context, issue issuetracker.Issue) (InitiativeView, error) {
	if err := domain.RequireText("title", issue.Title); err != nil {
		return InitiativeView{}, err
	}
	brief := issuetracker.Text(issue)
	var view InitiativeView
	err := s.InTx(ctx, func(tx *Service) error {
		var err error
		if view, err = tx.createInitiative(ctx, InitiativeInput{Title: issue.Title, Brief: brief}); err != nil {
			return err
		}
		id, err := domain.ParseID(domain.KindInitiative, view.ID)
		if err != nil {
			return err
		}
		_, err = tx.createSource(ctx, domain.InitiativeSource{
			InitiativeID: id,
			Provider:     issue.Ref.Provider,
			Namespace:    issue.Ref.Namespace,
			Repository:   issue.Ref.Repository,
			IssueNumber:  issue.Ref.Number,
			URL:          strings.TrimSpace(issue.URL),
			SnapshotHash: issuetracker.Hash(brief),
			Revision:     issue.Revision,
			CheckedAt:    time.Now().UTC(),
		})
		return err
	})
	return view, err
}
