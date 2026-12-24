package sqlite

import (
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store/sqlmigrate"
)

func TestMigrationLeavesExistingEventsWithoutAnActor(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ralph.db")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	ms, err := sqlmigrate.Load(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	const last = 16
	if len(ms) <= last || ms[last].Name != "0017_event_actor.sql" {
		t.Fatalf("migration %d is not 0017_event_actor.sql", last+1)
	}
	stmts := []string{`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`}
	for _, m := range ms[:last] {
		stmts = append(stmts, m.SQL,
			`INSERT INTO schema_migrations VALUES (`+strconv.Itoa(m.Version)+`, '`+m.Name+`', '2026-01-01T00:00:00Z')`)
	}
	stmts = append(stmts,
		`INSERT INTO projects (id, stable_id, slug, name, created_at, updated_at) VALUES (1, 's', 'kept', 'Kept', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		`INSERT INTO events (project_id, type, version, kind, resource_id, payload, created_at) VALUES (1, 'task.created', 1, 'task', 7, '{}', '2026-01-01T00:00:00Z')`)
	for _, stmt := range stmts {
		if _, err := old.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s := openStore(t, path)
	got, err := s.ListEvents(t.Context(), 1, event.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ResourceID != 7 || got[0].ActorID != 0 || got[0].Actor != "" {
		t.Fatalf("events after the upgrade = %+v, want the old one with no actor", got)
	}
}
