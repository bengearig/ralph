package postgres

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/postgres/postgrestest"
)

// indexedStore is a migrated store with a vector index for vectors of length 3.
func indexedStore(t *testing.T) *Store {
	t.Helper()
	url, schema := postgrestest.Schema(t)
	if _, err := Upgrade(t.Context(), url, []int{3}, false, migrateOptions(schema)...); err != nil {
		t.Fatal(err)
	}
	return openStore(t, url, schema)
}

// forceIndex makes the planner take an index where one can serve, which on
// little data it otherwise would not.
func forceIndex(t *testing.T, s *Store) {
	t.Helper()
	for _, setting := range []string{"enable_seqscan", "enable_sort"} {
		if _, err := s.q.Exec(t.Context(), `SET LOCAL `+setting+` = off`); err != nil {
			t.Fatal(err)
		}
	}
}

func explain(t *testing.T, s *Store, sql string, args []any) string {
	t.Helper()
	rows, err := s.q.Query(t.Context(), `EXPLAIN `+sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

func TestSimilarChunksCanUseTheIndexOfAConfiguredLength(t *testing.T) {
	t.Parallel()
	s := indexedStore(t)
	ctx := t.Context()
	projectID, owner := chunkOwnerFixture(t, s)
	if err := s.ReplaceChunks(ctx, owner, []store.Chunk{
		{Text: "a", ContentHash: "a", Model: "m", Embedding: []float32{1, 0, 0}},
		{Text: "b", ContentHash: "b", Model: "m", Embedding: []float32{1, 0}},
	}); err != nil {
		t.Fatal(err)
	}
	filters := map[string]store.ChunkFilter{
		"project":  {ProjectID: projectID},
		"narrowed": {ProjectID: projectID, InitiativeID: 1, Kinds: []domain.Kind{domain.KindTask}, ExcludeArchived: true},
	}
	err := s.inTx(ctx, func(tx *Store) error {
		forceIndex(t, tx)
		for name, f := range filters {
			sql, args := nearestQuery("m", []float32{1, 0, 0}, f, minNearest)
			if plan := explain(t, tx, sql, args); !strings.Contains(plan, vectorIndexPrefix+"3") {
				t.Errorf("%s filter: the plan does not use the index:\n%s", name, plan)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSimilarChunksFillsTheLimitPastArchivedChunks(t *testing.T) {
	t.Parallel()
	s := indexedStore(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p := domain.Project{Slug: "p", Name: "P"}
	must(s.CreateProject(ctx, &p))
	add := func(slug string, chunks []store.Chunk) int64 {
		d := domain.Document{ProjectID: p.ID, Kind: domain.DocDesign, Slug: slug, Title: slug}
		must(s.CreateDocument(ctx, &d))
		must(s.ReplaceChunks(ctx, store.Owner{Kind: domain.KindDocument, ID: d.ID}, chunks))
		return d.ID
	}
	// Far more archived chunks near the query than an index scan first returns.
	var near []store.Chunk
	for i := range 300 {
		near = append(near, store.Chunk{
			Text: fmt.Sprint(i), ContentHash: fmt.Sprint(i), Model: "m",
			Embedding: []float32{100, float32(i%17) / 10, float32(i) / 100},
		})
	}
	must(s.SetDocumentArchived(ctx, add("archived", near), time.Now()))
	const limit = 5
	for i := range limit + 1 {
		add(fmt.Sprintf("live%d", i), []store.Chunk{{
			Text: fmt.Sprintf("live %d", i), ContentHash: "h", Model: "m",
			Embedding: []float32{1, float32(i + 1), 0},
		}})
	}

	f := store.ChunkFilter{ProjectID: p.ID, ExcludeArchived: true}
	query := []float32{1, 0, 0}
	err := s.inTx(ctx, func(tx *Store) error {
		forceIndex(t, tx)
		sql, args := nearestQuery("m", query, f, minNearest)
		if plan := explain(t, tx, sql, args); !strings.Contains(plan, vectorIndexPrefix+"3") {
			t.Fatalf("the plan does not use the index:\n%s", plan)
		}
		// The index alone goes on past the archived chunks.
		if got := count(t, tx, `SELECT COUNT(*) FROM (`+sql+`) nearest`, args...); got != limit+1 {
			t.Errorf("the index returns %d chunks, want %d", got, limit+1)
		}
		hits, err := tx.SimilarChunks(ctx, "m", query, f, limit)
		if err != nil {
			return err
		}
		if len(hits) != limit {
			t.Fatalf("%d hits, want %d", len(hits), limit)
		}
		for i, h := range hits {
			if want := fmt.Sprintf("live %d", i); h.Chunk.Text != want {
				t.Errorf("hit %d = %q, want %q", i, h.Chunk.Text, want)
			}
		}
		return nil
	})
	must(err)
}

func TestRankNearestAsksForMoreWhenTheCutCouldMatter(t *testing.T) {
	t.Parallel()
	hits := func(scores ...float64) []store.SimilarHit {
		out := make([]store.SimilarHit, len(scores))
		for i, score := range scores {
			id := int64(i + 1)
			out[i] = store.SimilarHit{Chunk: store.Chunk{ID: id, Owner: store.Owner{Kind: domain.KindTask, ID: id}}, Score: score}
		}
		return out
	}
	tests := []struct {
		name     string
		near     []store.SimilarHit
		limit, k int
		want     bool
	}{
		{"too few owners", hits(0.9), 2, 1, false},
		{"everything read", hits(0.9, 0.9), 1, 3, true},
		{"clear of the cut", hits(0.9, 0.5, 0.4), 2, 3, true},
		{"tied with the cut", hits(0.9, 0.5, 0.5), 2, 3, false},
		{"within rounding of the cut", hits(0.9, 0.5, 0.49999), 2, 3, false},
		{"not above a zero vector", hits(-0.1, -0.5), 1, 2, false},
	}
	for _, tc := range tests {
		if _, got := rankNearest(tc.near, tc.limit, tc.k); got != tc.want {
			t.Errorf("%s: settled = %v, want %v", tc.name, got, tc.want)
		}
	}
}
