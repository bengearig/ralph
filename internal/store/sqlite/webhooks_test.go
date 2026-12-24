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
	"github.com/bengearig/ralph/internal/webhook"
)

func TestMigrationsIncludeWebhooks(t *testing.T) {
	t.Parallel()

	t.Run("fresh database", func(t *testing.T) {
		t.Parallel()
		s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
		tables := schemaObjects(t, s.db, "table")
		for _, want := range []string{"webhook_subscriptions", "webhook_deliveries"} {
			if !slices.Contains(tables, want) {
				t.Errorf("tables %v lack %s", tables, want)
			}
		}
	})

	t.Run("upgrade from the previous migration keeps existing data", func(t *testing.T) {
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
		const last = 5
		if len(ms) <= last || ms[last].Name != "0006_webhooks.sql" {
			t.Fatalf("migration %d is not 0006_webhooks.sql", last+1)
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
		w := webhook.Subscription{ProjectID: p.ID, Name: "alerts", URL: "https://example.test", SecretEnv: "SECRET", Active: true}
		if err := s.CreateWebhook(t.Context(), &w); err != nil {
			t.Fatalf("CreateWebhook after upgrade: %v", err)
		}
		if got, err := s.ListWebhooks(t.Context(), p.ID, true); err != nil || len(got) != 1 {
			t.Fatalf("ListWebhooks = %v, err %v, want 1 subscription", got, err)
		}
	})
}

func TestDeletingAnEventRemovesItsWebhookDeliveries(t *testing.T) {
	t.Parallel()
	s, p, _ := planningFixture(t)
	e := event.Event{ProjectID: p.ID, Type: event.TaskCreated, Version: 1, Kind: "task", ResourceID: 1, Payload: []byte(`{}`)}
	if err := s.AppendEvent(t.Context(), &e); err != nil {
		t.Fatal(err)
	}
	w := webhook.Subscription{ProjectID: p.ID, Name: "alerts", URL: "https://example.test", SecretEnv: "SECRET", Active: true}
	if err := s.CreateWebhook(t.Context(), &w); err != nil {
		t.Fatal(err)
	}
	d := webhook.Delivery{EventID: e.ID, SubscriptionID: w.ID, Attempts: 1, UpdatedAt: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)}
	if err := s.SaveWebhookDelivery(t.Context(), &d); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `DELETE FROM events WHERE id = ?`, e.ID); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM webhook_deliveries`); n != 0 {
		t.Errorf("%d webhook deliveries remain after the event delete", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM webhook_subscriptions`); n != 1 {
		t.Errorf("%d subscriptions remain, want 1", n)
	}
}

func TestProjectDeleteRemovesWebhooks(t *testing.T) {
	t.Parallel()
	s, p, _ := planningFixture(t)
	w := webhook.Subscription{ProjectID: p.ID, Name: "alerts", URL: "https://example.test", SecretEnv: "SECRET", Active: true}
	if err := s.CreateWebhook(t.Context(), &w); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `DELETE FROM projects WHERE id = ?`, p.ID); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM webhook_subscriptions`); n != 0 {
		t.Errorf("%d subscriptions remain after the project delete", n)
	}
}
