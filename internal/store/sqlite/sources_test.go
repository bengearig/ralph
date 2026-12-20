package sqlite

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestMigrationsIncludeInitiativeSources(t *testing.T) {
	t.Parallel()

	s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
	ctx := t.Context()
	if tables := schemaObjects(t, s.db, "table"); !slices.Contains(tables, "initiative_sources") {
		t.Errorf("tables %v lack initiative_sources", tables)
	}
	if indexes := schemaObjects(t, s.db, "index"); !slices.Contains(indexes, "initiative_sources_issue") {
		t.Errorf("indexes %v lack initiative_sources_issue", indexes)
	}

	exec := func(query string) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`INSERT INTO projects (id, stable_id, slug, name, created_at, updated_at) VALUES (1, 'p', 'p', 'P', 't', 't')`)
	exec(`INSERT INTO initiatives (id, stable_id, project_id, slug, title, brief, created_at, updated_at) VALUES (1, 'x', 1, 'i', 'I', '', 't', 't')`)
	exec(`INSERT INTO initiative_sources (initiative_id, provider, namespace, repository, issue_number, created_at, updated_at) VALUES (1, 'github', 'a', 'b', 1, 't', 't')`)
	exec(`DELETE FROM initiatives WHERE id = 1`)
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM initiative_sources`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d sources left after deleting the initiative, want 0", n)
	}
}
