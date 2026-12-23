package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/store"
)

// SearchInput is a search request. A zero Limit uses Options.SearchLimit.
type SearchInput struct {
	Query           string
	Kinds           []domain.Kind
	InitiativeID    int64
	Limit           int
	IncludeArchived bool
}

// HitView is one search hit as callers see it.
type HitView struct {
	ID           string  `json:"id"`
	Kind         string  `json:"kind"`
	Title        string  `json:"title"`
	InitiativeID string  `json:"initiative_id,omitempty"`
	Score        float64 `json:"score"`
	Snippet      string  `json:"snippet"`
}

// SearchView is a search result as callers see it.
type SearchView struct {
	Mode     string    `json:"mode"`
	Hits     []HitView `json:"hits"`
	Pending  int       `json:"pending"`
	Warnings []string  `json:"warnings,omitempty"`
}

const defaultSearchLimit = 10

// Search finds the project's initiatives, milestones, tasks and documents
// closest to the query.
func (s *Service) Search(ctx context.Context, in SearchInput) (SearchView, error) {
	if strings.TrimSpace(in.Query) == "" {
		return SearchView{}, fmt.Errorf("%w: a search needs a query", domain.ErrInvalid)
	}
	if s.index == nil {
		return SearchView{}, errors.New("search index is not configured")
	}
	for _, k := range in.Kinds {
		switch k {
		case domain.KindInitiative, domain.KindMilestone, domain.KindTask, domain.KindDocument:
		default:
			return SearchView{}, fmt.Errorf("%w: cannot search kind %q (want initiative, milestone, task or document)", domain.ErrInvalid, k)
		}
	}
	if in.InitiativeID != 0 {
		if _, err := s.ownInitiative(ctx, in.InitiativeID); err != nil {
			return SearchView{}, err
		}
	}
	limit := in.Limit
	if limit < 1 {
		limit = s.searchLimit
	}
	if limit < 1 {
		limit = defaultSearchLimit
	}

	res, err := s.index.Search(ctx, s.store, s.projectID, search.Query{
		Text:            in.Query,
		Kinds:           slices.Clone(in.Kinds),
		InitiativeID:    in.InitiativeID,
		Limit:           limit,
		IncludeArchived: in.IncludeArchived,
	})
	if err != nil {
		return SearchView{}, err
	}
	view := SearchView{Mode: res.Mode, Hits: make([]HitView, 0, len(res.Hits)), Pending: res.Pending, Warnings: res.Warnings}
	for _, h := range res.Hits {
		title, err := s.ownerTitle(ctx, h.Owner)
		if errors.Is(err, store.ErrNotFound) {
			s.log.Warn("search hit dropped: owner no longer exists", "owner", domain.FormatID(h.Owner.Kind, h.Owner.ID))
			continue
		}
		if err != nil {
			return SearchView{}, err
		}
		hv := HitView{
			ID:      domain.FormatID(h.Owner.Kind, h.Owner.ID),
			Kind:    string(h.Owner.Kind),
			Title:   title,
			Score:   h.Score,
			Snippet: h.Snippet,
		}
		if h.InitiativeID != 0 {
			i, err := s.store.GetInitiative(ctx, h.InitiativeID)
			if err != nil {
				return SearchView{}, err
			}
			// A one-off's parent is never named.
			if !i.Implicit {
				hv.InitiativeID = domain.FormatID(domain.KindInitiative, h.InitiativeID)
			}
		}
		view.Hits = append(view.Hits, hv)
	}
	return view, nil
}

func (s *Service) ownerTitle(ctx context.Context, o store.Owner) (string, error) {
	switch o.Kind {
	case domain.KindInitiative:
		i, err := s.store.GetInitiative(ctx, o.ID)
		return i.Title, err
	case domain.KindMilestone:
		m, err := s.store.GetMilestone(ctx, o.ID)
		return m.Title, err
	case domain.KindTask:
		t, err := s.store.GetTask(ctx, o.ID)
		return t.Title, err
	case domain.KindDocument:
		d, err := s.store.GetDocument(ctx, o.ID)
		return d.Title, err
	}
	return "", fmt.Errorf("unexpected hit kind %q", o.Kind)
}
