package postgres

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/store/storetest"
)

func populatedSQLite(t *testing.T) store.DatabaseSnapshot {
	t.Helper()
	source, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "source.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	storetest.Populate(t, source)
	d, err := store.ReadDatabase(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRestoreDatabaseFromSQLite(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	d := populatedSQLite(t)
	if err := s.RestoreDatabase(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	got, err := store.ReadDatabase(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	storetest.SameDatabase(t, got, d)
	storetest.CheckContinuesIDs(t, s, d)
}

func TestRestoreDatabaseRefusesTextPostgresCannotHold(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	good := populatedSQLite(t)
	for row, mutate := range map[string]func(*store.DatabaseSnapshot){
		"project":         func(d *store.DatabaseSnapshot) { d.Projects[0].Name = "secret\x00" },
		"principal":       func(d *store.DatabaseSnapshot) { d.Principals[0].Name = "secret\x00" },
		"API key":         func(d *store.DatabaseSnapshot) { d.APIKeys[0].Name = "secret\xff" },
		"webhook":         func(d *store.DatabaseSnapshot) { d.Webhooks[0].URL = "secret\x00" },
		"card job":        func(d *store.DatabaseSnapshot) { d.CardJobs[0].Error = "secret\x00" },
		"origin ID":       func(d *store.DatabaseSnapshot) { d.OriginIDs[0].StoreID = "secret\x00" },
		"metadata (note)": func(d *store.DatabaseSnapshot) { d.Meta["note"] = "secret\x00" },
		"task":            func(d *store.DatabaseSnapshot) { d.Tasks[0].Title = "secret\x00" },
		"repository":      func(d *store.DatabaseSnapshot) { d.Repositories[0].RemoteURL = "secret\x00" },
	} {
		d := good
		d.Projects = append([]domain.Project{}, good.Projects...)
		d.Principals = append([]domain.Principal{}, good.Principals...)
		d.APIKeys = append([]domain.APIKey{}, good.APIKeys...)
		d.Webhooks = append(good.Webhooks[:0:0], good.Webhooks...)
		d.CardJobs = append(good.CardJobs[:0:0], good.CardJobs...)
		d.OriginIDs = append([]store.OriginID{}, good.OriginIDs...)
		d.Tasks = append([]domain.Task{}, good.Tasks...)
		d.Repositories = append([]domain.Repository{}, good.Repositories...)
		d.Meta = map[string]string{"note": good.Meta["note"]}
		mutate(&d)
		for _, restore := range []func(context.Context, store.DatabaseSnapshot) error{s.CheckDatabaseRestore, s.RestoreDatabase} {
			err := restore(t.Context(), d)
			if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "restoring "+row) ||
				strings.Contains(err.Error(), "secret") {
				t.Errorf("%s: err = %v, want %v naming the row without the value", row, err, domain.ErrInvalid)
			}
			if n := count(t, s, `SELECT COUNT(*) FROM projects`); n != 0 {
				t.Errorf("%s: %d projects after a refused restore", row, n)
			}
		}
	}
}
