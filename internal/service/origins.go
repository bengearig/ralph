package service

import (
	"context"

	"github.com/bengearig/ralph/internal/domain"
)

// originIDs returns the display IDs the resource has in other clones, or nil.
func (s *Service) originIDs(ctx context.Context, kind domain.Kind, id int64) ([]OriginIDView, error) {
	rows, err := s.store.ListOriginIDs(ctx, kind, id)
	if err != nil {
		return nil, err
	}
	var out []OriginIDView
	for _, r := range rows {
		out = append(out, OriginIDView{Store: r.StoreID, ID: domain.FormatID(kind, r.Display)})
	}
	return out, nil
}
