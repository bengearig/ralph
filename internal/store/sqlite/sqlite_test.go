package sqlite

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlmigrate"
	"github.com/bengearig/ralph/internal/store/storetest"
)

func openStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path, WithoutSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestConformance(t *testing.T) {
	t.Parallel()
	factory := func(t *testing.T) store.Store {
		return openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
	}
	storetest.Run(t, factory)
	storetest.RunIdentity(t, factory)
}

func TestMigrations(t *testing.T) {
	t.Parallel()
	tables := []string{
		"projects", "repositories", "initiatives", "milestones", "milestone_dependencies",
		"tasks", "task_notes", "documents", "store_meta", "schema_migrations",
		"principals", "api_keys", "project_access",
	}

	t.Run("fresh database reaches the highest version", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "ralph.db")
		s := openStore(t, path)
		ms, err := sqlmigrate.Load(migrationFS)
		if err != nil {
			t.Fatal(err)
		}
		var version, count int
		if err := s.db.QueryRowContext(t.Context(), `SELECT MAX(version), COUNT(*) FROM schema_migrations`).Scan(&version, &count); err != nil {
			t.Fatal(err)
		}
		if version != len(ms) || count != len(ms) {
			t.Errorf("version %d with %d rows, want %d", version, count, len(ms))
		}
		for _, table := range tables {
			var n int
			if err := s.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil || n != 1 {
				t.Errorf("table %s: count %d, err %v", table, n, err)
			}
		}
	})

	t.Run("initiatives gain empty parent card and sprint columns", func(t *testing.T) {
		t.Parallel()
		s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
		ctx := t.Context()
		if _, err := s.db.ExecContext(ctx, `INSERT INTO projects (stable_id, slug, name, created_at, updated_at) VALUES ('p', 'p', 'P', 'x', 'x')`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO initiatives (stable_id, project_id, slug, title, brief, created_at, updated_at) VALUES ('i', 1, 'i', 'I', '', 'x', 'x')`); err != nil {
			t.Fatal(err)
		}
		var parent, sprint string
		if err := s.db.QueryRowContext(ctx, `SELECT parent_card, sprint FROM initiatives`).Scan(&parent, &sprint); err != nil {
			t.Fatal(err)
		}
		if parent != "" || sprint != "" {
			t.Errorf("defaults = %q, %q, want empty", parent, sprint)
		}
	})

	t.Run("initiatives gain an implicit column defaulting to 0 that refuses other values", func(t *testing.T) {
		t.Parallel()
		s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
		ctx := t.Context()
		if _, err := s.db.ExecContext(ctx, `INSERT INTO projects (stable_id, slug, name, created_at, updated_at) VALUES ('p', 'p', 'P', 'x', 'x')`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO initiatives (stable_id, project_id, slug, title, brief, created_at, updated_at) VALUES ('i', 1, 'i', 'I', '', 'x', 'x')`); err != nil {
			t.Fatal(err)
		}
		var implicit int
		if err := s.db.QueryRowContext(ctx, `SELECT implicit FROM initiatives`).Scan(&implicit); err != nil {
			t.Fatal(err)
		}
		if implicit != 0 {
			t.Errorf("default = %d, want 0", implicit)
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO initiatives (stable_id, project_id, slug, title, brief, implicit, created_at, updated_at) VALUES ('j', 1, 'j', 'J', '', 2, 'x', 'x')`); err == nil {
			t.Error("implicit = 2 accepted, want the CHECK to refuse it")
		}
	})

	t.Run("cards gain an empty parent key column", func(t *testing.T) {
		t.Parallel()
		s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
		ctx := t.Context()
		if _, err := s.db.ExecContext(ctx, `INSERT INTO cards (kind, entity_id, provider) VALUES ('task', 1, 'jira')`); err != nil {
			t.Fatal(err)
		}
		var parent string
		if err := s.db.QueryRowContext(ctx, `SELECT parent_key FROM cards`).Scan(&parent); err != nil {
			t.Fatal(err)
		}
		if parent != "" {
			t.Errorf("default = %q, want empty", parent)
		}
	})

	t.Run("reopening applies nothing", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "ralph.db")
		first := openStore(t, path)
		var applied string
		if err := first.db.QueryRowContext(t.Context(), `SELECT applied_at FROM schema_migrations WHERE version = 1`).Scan(&applied); err != nil {
			t.Fatal(err)
		}
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
		second := openStore(t, path)
		var again string
		var count int
		if err := second.db.QueryRowContext(t.Context(), `SELECT applied_at, (SELECT COUNT(*) FROM schema_migrations) FROM schema_migrations WHERE version = 1`).Scan(&again, &count); err != nil {
			t.Fatal(err)
		}
		ms, err := sqlmigrate.Load(migrationFS)
		if err != nil {
			t.Fatal(err)
		}
		if again != applied || count != len(ms) {
			t.Errorf("applied_at %q then %q, %d rows, want %d", applied, again, count, len(ms))
		}
	})

	t.Run("newer database is refused", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "ralph.db")
		s := openStore(t, path)
		if _, err := s.db.ExecContext(t.Context(), `INSERT INTO schema_migrations (version, name, applied_at) VALUES (999, '0999_future.sql', 'x')`); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		_, err := Open(t.Context(), path)
		if err == nil {
			t.Fatal("Open succeeded on a newer database")
		}
		for _, want := range []string{"database schema version 999 is newer than this build supports", "upgrade " + names.Binary} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q lacks %q", err, want)
			}
		}
	})

	t.Run("loader checks the numbering", func(t *testing.T) {
		t.Parallel()
		file := &fstest.MapFile{Data: []byte("SELECT 1;")}
		cases := []struct {
			name    string
			files   []string
			wantErr string
		}{
			{"contiguous", []string{"0001_a.sql", "0002_b.sql"}, ""},
			{"gap", []string{"0001_a.sql", "0003_c.sql"}, "without a gap"},
			{"starts late", []string{"0002_b.sql"}, "want 1"},
			{"duplicate", []string{"0001_a.sql", "0001_b.sql"}, "share number 1"},
			{"bad name", []string{"init.sql"}, "NNNN_name.sql"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				fsys := fstest.MapFS{}
				for _, f := range tc.files {
					fsys[sqlmigrate.Dir+"/"+f] = file
				}
				ms, err := sqlmigrate.Load(fsys)
				if tc.wantErr == "" {
					if err != nil || len(ms) != len(tc.files) {
						t.Fatalf("got %d migrations, err %v", len(ms), err)
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
				}
			})
		}
	})
}

func TestOpenRejectsBadPath(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, bad := range []string{"ralph.db?mode=ro", "ralph#.db"} {
		if s, err := Open(t.Context(), filepath.Join(dir, bad)); err == nil {
			_ = s.Close()
			t.Errorf("Open(%q) succeeded", bad)
		}
	}
	nested := filepath.Join(dir, "a", "b", "ralph.db")
	openStore(t, nested)
}

func TestConcurrentHandles(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ralph.db")
	handles := []*Store{openStore(t, path), openStore(t, path)}
	const workers, each = 8, 5
	var wg sync.WaitGroup
	errc := make(chan error, workers*each)
	for w := range workers {
		wg.Go(func() {
			for n := range each {
				p := domain.Project{Slug: fmt.Sprintf("p-%d-%d", w, n), Name: "Project"}
				errc <- handles[w%len(handles)].CreateProject(t.Context(), &p)
			}
		})
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		if err != nil {
			t.Errorf("CreateProject: %v", err)
		}
	}
	list, err := handles[0].ListProjects(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ids := map[int64]bool{}
	for _, p := range list {
		ids[p.ID] = true
	}
	if len(list) != workers*each || len(ids) != workers*each {
		t.Fatalf("%d projects, %d distinct IDs, want %d", len(list), len(ids), workers*each)
	}
}

func TestCloseInsideTransaction(t *testing.T) {
	t.Parallel()
	s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
	err := s.InTx(t.Context(), func(tx store.Store) error { return tx.Close() })
	if err == nil {
		t.Fatal("Close inside a transaction succeeded")
	}
}

func pragmaValue(t *testing.T, s *Store, name string) string {
	t.Helper()
	var v string
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA "+name).Scan(&v); err != nil {
		t.Fatalf("PRAGMA %s: %v", name, err)
	}
	return v
}

func TestOpenDefaultsAreDurable(t *testing.T) {
	t.Parallel()
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "ralph.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for name, want := range map[string]string{"synchronous": "1", "journal_mode": "wal", "foreign_keys": "1"} {
		if got := pragmaValue(t, s, name); got != want {
			t.Errorf("PRAGMA %s = %q, want %q", name, got, want)
		}
	}
}

func TestOpenWithoutSync(t *testing.T) {
	t.Parallel()
	s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
	for name, want := range map[string]string{"synchronous": "0", "journal_mode": "wal", "foreign_keys": "1"} {
		if got := pragmaValue(t, s, name); got != want {
			t.Errorf("PRAGMA %s = %q, want %q", name, got, want)
		}
	}
	ms, err := sqlmigrate.Load(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	var version, count int
	if err := s.db.QueryRowContext(t.Context(), `SELECT MAX(version), COUNT(*) FROM schema_migrations`).Scan(&version, &count); err != nil {
		t.Fatal(err)
	}
	if version != len(ms) || count != len(ms) {
		t.Errorf("version %d with %d rows, want %d", version, count, len(ms))
	}
	p := &domain.Project{Slug: "demo", Name: "Demo"}
	if err := s.CreateProject(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetProject(t.Context(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Slug != "demo" || got.Name != "Demo" {
		t.Errorf("project = %+v", got)
	}
}
