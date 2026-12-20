package sqlite

import (
	"path/filepath"
	"testing"
)

func TestMigrationsAddMilestoneMergedAt(t *testing.T) {
	t.Parallel()

	s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
	ctx := t.Context()
	var colType, dflt string
	var notNull int
	err := s.db.QueryRowContext(ctx,
		`SELECT type, "notnull", dflt_value FROM pragma_table_info('milestones') WHERE name = 'merged_at'`).
		Scan(&colType, &notNull, &dflt)
	if err != nil {
		t.Fatalf("merged_at column: %v", err)
	}
	if colType != "TEXT" || notNull != 1 || dflt != "''" {
		t.Errorf("merged_at = type %q notnull %d default %s, want TEXT, 1, ''", colType, notNull, dflt)
	}
}
