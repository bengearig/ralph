package service

import (
	"context"
	"errors"

	"github.com/bengearig/ralph/internal/store"
)

// Sources of the store identifier.
const (
	StoreIDSourceConfig = "config"
	StoreIDSourceStore  = "store"
	StoreIDSourceNone   = "none"
)

// StoreID returns the identifier that stamps this clone's cards and where it
// came from: the setting wins, then the identifier kept in the store. With
// neither, create generates and keeps one; otherwise the result is empty with
// source none and nothing is written.
func (s *Service) StoreID(ctx context.Context, create bool) (id, source string, err error) {
	if s.storeID != "" {
		return s.storeID, StoreIDSourceConfig, nil
	}
	id, err = store.StoreID(ctx, s.store)
	switch {
	case err == nil:
		return id, StoreIDSourceStore, nil
	case !errors.Is(err, store.ErrNotFound):
		return "", "", err
	case !create:
		return "", StoreIDSourceNone, nil
	}
	id, err = store.EnsureStoreIDAvoiding(ctx, s.store, s.newStoreID, s.takenStoreIDs)
	if err != nil {
		return "", "", err
	}
	return id, StoreIDSourceStore, nil
}
