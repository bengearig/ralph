package sqlite

import (
	"database/sql"
	"math"
	"path/filepath"
	"slices"
	"testing"
	"unicode/utf8"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlmigrate"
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
		ms, err := sqlmigrate.Load(migrationFS)
		if err != nil {
			t.Fatal(err)
		}
		for _, stmt := range []string{
			`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)`,
			ms[0].SQL,
			`INSERT INTO schema_migrations VALUES (1, '` + ms[0].Name + `', '2026-01-01T00:00:00Z')`,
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

func TestKeywordScoreIsBM25(t *testing.T) {
	t.Parallel()
	s, p, i := planningFixture(t)
	owner := store.Owner{Kind: domain.KindInitiative, ID: i.ID}
	texts := []string{
		"zebra zebra zebra",
		"Zébra \x01\x02 gnu \x01",
		"gnu\x00 zebra zebras",
		"\x00zebra",
		"nothing here",
	}
	chunks := make([]store.Chunk, len(texts))
	total := 0
	for n, text := range texts {
		chunks[n] = store.Chunk{Text: text, ContentHash: text}
		total += utf8.RuneCountInString(text)
	}
	if err := s.ReplaceChunks(t.Context(), owner, chunks); err != nil {
		t.Fatal(err)
	}
	mean := float64(total) / float64(len(texts))
	// df is 4 of 5 chunks.
	idf := math.Log(1 + 1.5/4.5)
	want := map[string]float64{}
	for text, tf := range map[string]float64{texts[0]: 3, texts[1]: 1, texts[2]: 2, texts[3]: 1} {
		norm := 0.25 + 0.75*float64(utf8.RuneCountInString(text))/mean
		want[text] = idf * tf * 2.2 / (tf + 1.2*norm)
	}

	for _, query := range []string{"zebra", "zebra ZEBRA, Zebra"} {
		hits, err := s.KeywordSearch(t.Context(), query, store.ChunkFilter{ProjectID: p.ID}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != len(want) {
			t.Fatalf("query %q: %d hits, want %d", query, len(hits), len(want))
		}
		for _, h := range hits {
			if math.Abs(h.Score-want[h.Chunk.Text]) > 1e-12 {
				t.Errorf("query %q: score of %q = %v, want %v", query, h.Chunk.Text, h.Score, want[h.Chunk.Text])
			}
		}
	}
}

func TestKeywordSearchBreaksTiesByChunkID(t *testing.T) {
	t.Parallel()
	s, p, i := planningFixture(t)
	owner := store.Owner{Kind: domain.KindInitiative, ID: i.ID}
	chunks := []store.Chunk{{Text: "tie", ContentHash: "a"}, {Text: "tie", ContentHash: "b"}, {Text: "tie", ContentHash: "c"}}
	if err := s.ReplaceChunks(t.Context(), owner, chunks); err != nil {
		t.Fatal(err)
	}
	hits, err := s.KeywordSearch(t.Context(), "tie", store.ChunkFilter{ProjectID: p.ID}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 || hits[0].Chunk.ID != chunks[0].ID || hits[1].Chunk.ID != chunks[1].ID {
		t.Errorf("hits = %+v, want chunks %d and %d", hits, chunks[0].ID, chunks[1].ID)
	}
}

func TestKeywordSearchInsideATransactionSeesItsWrites(t *testing.T) {
	t.Parallel()
	s, p, i := planningFixture(t)
	owner := store.Owner{Kind: domain.KindInitiative, ID: i.ID}
	err := s.InTx(t.Context(), func(tx store.Store) error {
		if err := tx.ReplaceChunks(t.Context(), owner, []store.Chunk{{Text: "pending", ContentHash: "h"}}); err != nil {
			return err
		}
		hits, err := tx.KeywordSearch(t.Context(), "pending", store.ChunkFilter{ProjectID: p.ID}, 0)
		if err == nil && len(hits) != 1 {
			t.Errorf("%d hits inside the transaction, want 1", len(hits))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReadTransactionKeepsItsSnapshotAndLetsWritersIn(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ralph.db")
	reader := openStore(t, path)
	writer, err := Open(t.Context(), path, WithoutSync(), WithBusyTimeout(0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	count := func(s *Store) int {
		t.Helper()
		var n int
		if err := s.q.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM projects`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	err = reader.inReadTx(t.Context(), func(tx *Store) error {
		before := count(tx)
		if err := writer.CreateProject(t.Context(), &domain.Project{Slug: "late", Name: "Late"}); err != nil {
			t.Errorf("write during a read transaction: %v", err)
		}
		if got := count(tx); got != before {
			t.Errorf("%d projects inside the read transaction, want %d", got, before)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := count(reader); n != 1 {
		t.Errorf("%d projects after the read transaction, want 1", n)
	}
}
