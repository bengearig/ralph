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

// taskOriginIDs is originIDs for all the project's tasks at once.
func (s *Service) taskOriginIDs(ctx context.Context) (map[int64][]OriginIDView, error) {
	rows, err := s.store.ListOriginIDsByProject(ctx, s.projectID)
	if err != nil {
		return nil, err
	}
	out := map[int64][]OriginIDView{}
	for _, r := range rows {
		if r.Kind == domain.KindTask {
			out[r.EntityID] = append(out[r.EntityID], OriginIDView{Store: r.StoreID, ID: domain.FormatID(r.Kind, r.Display)})
		}
	}
	return out, nil
}
