package sqlite

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

func schemaObjects(t *testing.T, db *sql.DB, kind string) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = ? ORDER BY name`, kind)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

func TestMigrationsIncludeChunks(t *testing.T) {
	t.Parallel()

	t.Run("fresh database", func(t *testing.T) {
		t.Parallel()
		s := openStore(t, filepath.Join(t.TempDir(), "ralph.db"))
		tables := schemaObjects(t, s.db, "table")
		for _, want := range []string{"chunks", "chunks_fts"} {
			if !slices.Contains(tables, want) {
				t.Errorf("tables %v lack %s", tables, want)
			}
		}
		triggers := schemaObjects(t, s.db, "trigger")
		for _, want := range []string{"initiatives_chunks_ad", "milestones_chunks_ad", "tasks_chunks_ad", "documents_chunks_ad"} {
			if !slices.Contains(triggers, want) {
				t.Errorf("triggers %v lack %s", triggers, want)
			}
		}
	})

	t.Run("upgrade keeps existing data", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "ralph.db")
		old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
		if err != nil {
			t.Fatal(err)
		}
		ms, err := loadMigrations(migrationFS)
		if err != nil {
			t.Fatal(err)
		}
		for _, stmt := range []string{
			`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`,
			ms[0].sql,
			`INSERT INTO schema_migrations VALUES (1, '` + ms[0].name + `', '2026-01-01T00:00:00Z')`,
			`INSERT INTO projects (stable_id, slug, name, created_at, updated_at) VALUES ('s', 'kept', 'Kept', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		} {
			if _, err := old.ExecContext(t.Context(), stmt); err != nil {
				t.Fatal(err)
			}
		}
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}

		s := openStore(t, path)
		got, err := s.GetProjectBySlug(t.Context(), "kept")
		if err != nil {
			t.Fatalf("project after upgrade: %v", err)
		}
		if !slices.Contains(schemaObjects(t, s.db, "table"), "chunks") {
			t.Error("upgrade did not create chunks")
		}
		i := domain.Initiative{ProjectID: got.ID, Slug: "i", Title: "I"}
		if err := s.CreateInitiative(t.Context(), &i); err != nil {
			t.Fatal(err)
		}
		owner := store.Owner{Kind: domain.KindInitiative, ID: i.ID}
		if err := s.ReplaceChunks(t.Context(), owner, []store.Chunk{{Text: "upgraded", ContentHash: "h"}}); err != nil {
			t.Fatal(err)
		}
		hits, err := s.KeywordSearch(t.Context(), "upgraded", store.ChunkFilter{ProjectID: got.ID}, 0)
		if err != nil || len(hits) != 1 {
			t.Fatalf("search after upgrade: %d hits, err %v", len(hits), err)
		}
	})
}

func countRows(t *testing.T, s *Store, query string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestProjectDeleteRemovesChunksAndFullTextRows(t *testing.T) {
	t.Parallel()
	s, p, i := planningFixture(t)
	m := createMilestone(t, s, i.ID, "m", 1)
	task := domain.Task{MilestoneID: m.ID, Title: "T", Status: domain.StatusTodo, Position: 1}
	if err := s.CreateTask(t.Context(), &task); err != nil {
		t.Fatal(err)
	}
	doc := domain.Document{ProjectID: p.ID, Kind: domain.DocDesign, Slug: "d", Title: "D"}
	if err := s.CreateDocument(t.Context(), &doc); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []store.Owner{
		{Kind: domain.KindInitiative, ID: i.ID}, {Kind: domain.KindMilestone, ID: m.ID},
		{Kind: domain.KindTask, ID: task.ID}, {Kind: domain.KindDocument, ID: doc.ID},
	} {
		if err := s.ReplaceChunks(t.Context(), owner, []store.Chunk{{Text: "vanishing marker", ContentHash: "h"}}); err != nil {
			t.Fatal(err)
		}
	}
	f := store.ChunkFilter{ProjectID: p.ID}
	if hits, err := s.KeywordSearch(t.Context(), "vanishing", f, 0); err != nil || len(hits) != 4 {
		t.Fatalf("before: %d hits, err %v", len(hits), err)
	}
	if _, err := s.db.ExecContext(t.Context(), `DELETE FROM projects WHERE id = ?`, p.ID); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM chunks`); n != 0 {
		t.Errorf("%d chunks remain after the project delete", n)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM chunks_fts WHERE chunks_fts MATCH 'vanishing'`); n != 0 {
		t.Errorf("%d full-text rows remain after the project delete", n)
	}
}

func TestEmbeddingIsStoredLittleEndianWithDimensions(t *testing.T) {
	t.Parallel()
	s, _, i := planningFixture(t)
	owner := store.Owner{Kind: domain.KindInitiative, ID: i.ID}
	if err := s.ReplaceChunks(t.Context(), owner, []store.Chunk{{Text: "bytes", ContentHash: "h"}}); err != nil {
		t.Fatal(err)
	}
	c, err := s.OwnerChunks(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetEmbedding(t.Context(), c[0].ID, "m", []float32{1, -2}); err != nil {
		t.Fatal(err)
	}
	var blob []byte
	var dims int
	if err := s.db.QueryRowContext(t.Context(), `SELECT embedding, dims FROM chunks WHERE id = ?`, c[0].ID).Scan(&blob, &dims); err != nil {
		t.Fatal(err)
	}
	want := []byte{0, 0, 0x80, 0x3f, 0, 0, 0, 0xc0}
	if !slices.Equal(blob, want) || dims != 2 {
		t.Errorf("blob %v with %d dims, want %v with 2", blob, dims, want)
	}
}
