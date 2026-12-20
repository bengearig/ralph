package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// CardView is a resource's card as callers see it. Pending is "create" or
// "update" when the card is behind its resource, derived when the view is
// built.
type CardView struct {
	Key       string `json:"key"`
	URL       string `json:"url"`
	Pending   string `json:"pending,omitempty"`
	LastError string `json:"last_error,omitempty"`
}

// cardReader builds card views, reading each kind's records once when bulk is
// set and one record at a time otherwise.
type cardReader struct {
	s       *Service
	bulk    bool
	records map[domain.Kind]map[int64]taskmanager.Record
}

func (s *Service) newCardReader(bulk bool) *cardReader {
	return &cardReader{s: s, bulk: bulk, records: map[domain.Kind]map[int64]taskmanager.Record{}}
}

func (r *cardReader) enabled() bool { return r.s.cardProvider != "" }

func (r *cardReader) lookup(ctx context.Context, kind domain.Kind, id int64) (taskmanager.Record, bool, error) {
	if !r.bulk {
		rec, err := r.s.store.GetCard(ctx, kind, id, r.s.cardProvider)
		switch {
		case err == nil:
			return rec, true, nil
		case errors.Is(err, store.ErrNotFound):
			return taskmanager.Record{}, false, nil
		}
		return taskmanager.Record{}, false, fmt.Errorf("get card record of %s: %w", domain.FormatID(kind, id), err)
	}
	byID, ok := r.records[kind]
	if !ok {
		recs, err := r.s.store.ListCards(ctx, r.s.cardProvider, kind)
		if err != nil {
			return taskmanager.Record{}, false, fmt.Errorf("list %s card records: %w", kind, err)
		}
		byID = make(map[int64]taskmanager.Record, len(recs))
		for _, rec := range recs {
			byID[rec.EntityID] = rec
		}
		r.records[kind] = byID
	}
	rec, ok := byID[id]
	return rec, ok, nil
}

// view returns the card of the resource, or nil when none is shown.
func (r *cardReader) view(ctx context.Context, kind domain.Kind, id int64) (*CardView, error) {
	if !r.enabled() {
		return nil, nil
	}
	rec, ok, err := r.lookup(ctx, kind, id)
	if err != nil || !ok {
		return nil, err
	}
	if rec.Key == "" && !r.s.cardKinds[kind] {
		return nil, nil
	}
	v := &CardView{Key: rec.Key, URL: rec.URL, LastError: rec.LastError}
	if rec.Key == "" {
		v.Pending = string(taskmanager.PendingCreate)
		return v, nil
	}
	src, err := r.s.CardRequest(ctx, kind, id)
	if err != nil {
		return v, nil
	}
	req := src.Request
	if src.Parent != nil {
		parent, _, err := r.lookup(ctx, src.Parent.Kind, src.Parent.ID)
		if err != nil {
			return nil, err
		}
		req.ParentKey = parent.Key
	}
	v.Pending = string(rec.Pending(req.Hash()))
	return v, nil
}
