package postgres

import (
	"errors"
	"testing"

	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
	"github.com/bengearig/ralph/internal/store/storetest"
)

// Naming no group would run every group.
var conformanceGroups = []string{
	"projects", "repositories", "initiatives", "milestones", "dependencies", "tasks", "notes", "documents", "events",
	"webhooks", "cards", "card jobs", "initiative sources", "plan sync base", "origin ids", "indexinbox", "imports", "meta",
	"project delete", "transactions",
}

func TestConformance(t *testing.T) {
	t.Parallel()
	postgrestest.URL(t)
	storetest.RunGroups(t, func(t *testing.T) store.Store {
		s, _, _ := migratedStore(t)
		return s
	}, conformanceGroups...)
}

func TestPortTransaction(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	set := func(tx store.Store, key string) error {
		_, err := tx.SetMetaIfAbsent(ctx, key, "v")
		return err
	}
	if err := s.InTx(ctx, func(tx store.Store) error { return set(tx, "kept") }); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("failure")
	err := s.InTx(ctx, func(tx store.Store) error {
		if err := set(tx, "dropped"); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("err = %v, want %v", err, failure)
	}
	if _, err := s.GetMeta(ctx, "kept"); err != nil {
		t.Errorf("the committed key: %v", err)
	}
	if _, err := s.GetMeta(ctx, "dropped"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the rolled back key: err = %v, want %v", err, store.ErrNotFound)
	}
}

func TestUnwrittenMethodsReportUnsupported(t *testing.T) {
	t.Parallel()
	_, err := new(Store).KeywordSearch(t.Context(), "word", store.ChunkFilter{ProjectID: 1}, 0)
	if !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("err = %v, want %v", err, errors.ErrUnsupported)
	}
}
