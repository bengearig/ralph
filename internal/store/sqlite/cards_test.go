package sqlite

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestMigrationsIncludeCards(t *testing.T) {
	t.Parallel()

	s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
	if tables := schemaObjects(t, s.db, "table"); !slices.Contains(tables, "cards") {
		t.Errorf("tables %v lack cards", tables)
	}
}
