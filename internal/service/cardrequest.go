package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// CardParent identifies the resource whose card is the parent of a card.
type CardParent struct {
	Kind domain.Kind
	ID   int64
}

// CardSource is a resource's card request and the resource its card hangs
// from; the request's ParentKey is left for the caller to fill, except for an
// initiative's, which is its parent_card.
type CardSource struct {
	Request taskmanager.CardRequest
	Parent  *CardParent
}

// CardRequest reads the resource as it is now and builds its card request. It
// returns store.ErrNotFound when the resource no longer exists or belongs to
// another project, and domain.ErrInvalid for a kind that has no card.
func (s *Service) CardRequest(ctx context.Context, kind domain.Kind, id int64) (CardSource, error) {
	src, err := s.cardRequest(ctx, kind, id)
	if err != nil || s.cardProvider == "" {
		return src, err
	}
	src.Request.StoreID, _, err = s.StoreID(ctx, true)
	if err != nil {
		return CardSource{}, err
	}
	return src, nil
}

func (s *Service) cardRequest(ctx context.Context, kind domain.Kind, id int64) (CardSource, error) {
	req := taskmanager.CardRequest{Kind: kind, ID: domain.FormatID(kind, id)}
	switch kind {
	case domain.KindInitiative:
		i, err := s.ownInitiative(ctx, id)
		if err != nil {
			return CardSource{}, err
		}
		req.Title, req.Description, req.ParentKey = i.Title, i.Brief, i.ParentCard
		return CardSource{Request: req}, nil
	case domain.KindMilestone:
		m, owner, err := s.ownMilestone(ctx, id)
		if err != nil {
			return CardSource{}, err
		}
		status, err := s.derivedStatus(ctx, id)
		if err != nil {
			return CardSource{}, err
		}
		req.Title, req.Description, req.Status = m.Title, m.Description, status
		req.Sprint = owner.Sprint
		return CardSource{Request: req, Parent: &CardParent{Kind: domain.KindInitiative, ID: m.InitiativeID}}, nil
	case domain.KindTask:
		t, _, _, err := s.ownTask(ctx, id)
		if err != nil {
			return CardSource{}, err
		}
		req.Title, req.Status = t.Title, string(t.Status)
		req.Description = t.Description
		if criteria := t.AcceptanceCriteria; strings.TrimSpace(criteria) != "" {
			req.Description += "\n\n## Acceptance criteria\n\n" + criteria
		}
		return CardSource{Request: req, Parent: &CardParent{Kind: domain.KindMilestone, ID: t.MilestoneID}}, nil
	default:
		return CardSource{}, fmt.Errorf("%w: a %s has no card", domain.ErrInvalid, kind)
	}
}
