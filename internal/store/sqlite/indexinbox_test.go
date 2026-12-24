package sqlite

import (
	"database/sql"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlmigrate"
)

func TestMigrationsIncludeIndexInbox(t *testing.T) {
	t.Parallel()

	t.Run("fresh database", func(t *testing.T) {
		t.Parallel()
		s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
		if tables := schemaObjects(t, s.db, "table"); !slices.Contains(tables, "index_inbox") {
			t.Errorf("tables %v lack index_inbox", tables)
		}
	})

	t.Run("upgrade from migration 4 keeps existing data", func(t *testing.T) {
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
		const last = 4
		if len(ms) <= last || ms[last].Name != "0005_index_inbox.sql" {
			t.Fatalf("migration %d is not 0005_index_inbox.sql", last+1)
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
		if !slices.Contains(schemaObjects(t, s.db, "table"), "index_inbox") {
			t.Fatal("upgrade did not create index_inbox")
		}
		i := domain.Initiative{ProjectID: p.ID, Slug: "init", Title: "Initiative"}
		if err := s.CreateInitiative(t.Context(), &i); err != nil {
			t.Fatal(err)
		}
		owner := store.Owner{Kind: domain.KindInitiative, ID: i.ID}
		if err := s.EnqueueIndex(t.Context(), p.ID, owner, time.Now()); err != nil {
			t.Fatal(err)
		}
		if n, err := s.CountIndexQueue(t.Context(), p.ID); err != nil || n != 1 {
			t.Fatalf("CountIndexQueue = %d, err %v, want 1", n, err)
		}
	})
}

func TestProjectDeleteRemovesIndexInbox(t *testing.T) {
	t.Parallel()
	s, p, i := planningFixture(t)
	if err := s.EnqueueIndex(t.Context(), p.ID, store.Owner{Kind: domain.KindInitiative, ID: i.ID}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `DELETE FROM projects WHERE id = ?`, p.ID); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM index_inbox`); n != 0 {
		t.Errorf("%d rows remain in index_inbox after the project delete", n)
	}
}
