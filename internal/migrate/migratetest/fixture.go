// Package migratetest builds proof of concept databases for tests. It is
// imported only by tests.
package migratetest

import (
	"database/sql"
	_ "embed"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// Seed selects what a fixture database holds besides the schema.
type Seed int

const (
	// SeedNone is the schema alone.
	SeedNone Seed = iota
	// SeedPlan adds a plan without card data.
	SeedPlan
	// SeedPlanWithCards adds a plan and card data.
	SeedPlanWithCards
)

var (
	//go:embed testdata/poc_schema.sql
	schemaSQL string
	//go:embed testdata/poc_seed.sql
	seedSQL string
	//go:embed testdata/poc_cards.sql
	cardsSQL string
)

// PoCDatabase creates a proof of concept database holding seed in a temporary
// directory and returns its path.
func PoCDatabase(t testing.TB, seed Seed) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "poc.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=synchronous(OFF)&_pragma=journal_mode(OFF)")
	if err != nil {
		t.Fatalf("opening fixture database: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("closing fixture database: %v", err)
		}
	}()
	scripts := []string{schemaSQL}
	if seed >= SeedPlan {
		scripts = append(scripts, seedSQL)
	}
	if seed >= SeedPlanWithCards {
		scripts = append(scripts, cardsSQL)
	}
	for _, script := range scripts {
		if _, err := db.ExecContext(t.Context(), script); err != nil {
			t.Fatalf("building fixture database: %v", err)
		}
	}
	return path
}
