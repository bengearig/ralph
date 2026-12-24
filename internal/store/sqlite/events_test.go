package sqlite

import (
	"database/sql"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store/sqlmigrate"
)

func TestMigrationsIncludeEvents(t *testing.T) {
	t.Parallel()

	t.Run("fresh database", func(t *testing.T) {
		t.Parallel()
		s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
		tables := schemaObjects(t, s.db, "table")
		for _, want := range []string{"events", "event_consumers", "event_deliveries"} {
			if !slices.Contains(tables, want) {
				t.Errorf("tables %v lack %s", tables, want)
			}
		}
	})

	t.Run("upgrade from migration 3 keeps existing data", func(t *testing.T) {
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
		const last = 3
		if len(ms) <= last || ms[last].Name != "0004_events.sql" {
			t.Fatalf("migration %d is not 0004_events.sql", last+1)
		}
		stmts := []string{`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`}
		for _, m := range ms[:last] {
			stmts = append(stmts, m.SQL,
				`INSERT INTO schema_migrations VALUES (`+strconv.Itoa(m.Version)+`, '`+m.Name+`', '2026-01-01T00:00:00Z')`)
		}
		stmts = append(stmts,
			`INSERT INTO projects (stable_id, slug, name, created_at, updated_at) VALUES ('s', 'kept', 'Kept', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`)
		for _, stmt := range stmts {
			if _, err := old.ExecContext(t.Context(), stmt); err != nil {
				t.Fatal(err)
			}
		}
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}

		s := openStore(t, path)
		p, err := s.GetProjectBySlug(t.Context(), "kept")
		if err != nil {
			t.Fatalf("project after upgrade: %v", err)
		}
		if !slices.Contains(schemaObjects(t, s.db, "table"), "events") {
			t.Fatal("upgrade did not create events")
		}
		e := event.Event{ProjectID: p.ID, Type: event.TaskCreated, Version: 1, Kind: "task", ResourceID: 1, Payload: []byte(`{}`)}
		if err := s.AppendEvent(t.Context(), &e); err != nil {
			t.Fatal(err)
		}
		if max, err := s.MaxEventID(t.Context(), p.ID); err != nil || max != e.ID {
			t.Fatalf("MaxEventID = %d, err %v, want %d", max, err, e.ID)
		}
	})
}

func TestProjectDeleteRemovesEventsAndDeliveries(t *testing.T) {
	t.Parallel()
	s, p, _ := planningFixture(t)
	e := event.Event{ProjectID: p.ID, Type: event.TaskCreated, Version: 1, Kind: "task", ResourceID: 1, Payload: []byte(`{}`)}
	if err := s.AppendEvent(t.Context(), &e); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateDeliveries(t.Context(), []event.Delivery{{EventID: e.ID, Consumer: "webhooks"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetConsumerMark(t.Context(), p.ID, "webhooks", e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `DELETE FROM projects WHERE id = ?`, p.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"events", "event_consumers", "event_deliveries"} {
		if n := countRows(t, s, `SELECT COUNT(*) FROM `+table); n != 0 {
			t.Errorf("%d rows remain in %s after the project delete", n, table)
		}
	}
}

func TestEventTimesAreStoredAsUTCText(t *testing.T) {
	t.Parallel()
	s, p, _ := planningFixture(t)
	zone := time.FixedZone("x", 5*3600)
	at := time.Date(2030, 1, 2, 3, 4, 5, 6, zone)
	e := event.Event{ProjectID: p.ID, Type: event.TaskCreated, Version: 1, Kind: "task", ResourceID: 1, Payload: []byte(`{}`), CreatedAt: at}
	if err := s.AppendEvent(t.Context(), &e); err != nil {
		t.Fatal(err)
	}
	var created string
	if err := s.db.QueryRowContext(t.Context(), `SELECT created_at FROM events WHERE id = ?`, e.ID).Scan(&created); err != nil {
		t.Fatal(err)
	}
	if want := formatTime(at); created != want || created != "2030-01-01T22:04:05.000000006Z" {
		t.Fatalf("created_at = %q, want %q", created, want)
	}
}
