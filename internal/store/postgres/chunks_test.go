package postgres

import (
	"errors"
	"math"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

type rankedText struct {
	owner store.Owner
	text  string
	score float64
}

// seedKeywordStore fills a new store with the same chunks and returns the
// project and one of its initiatives. New stores number the rows alike.
func seedKeywordStore(t *testing.T, st store.Store) (projectID, initiativeID int64) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p := domain.Project{Slug: "p", Name: "P"}
	must(st.CreateProject(ctx, &p))
	kept := domain.Initiative{ProjectID: p.ID, Slug: "kept", Title: "Kept"}
	must(st.CreateInitiative(ctx, &kept))
	gone := domain.Initiative{ProjectID: p.ID, Slug: "gone", Title: "Gone"}
	must(st.CreateInitiative(ctx, &gone))
	m := domain.Milestone{InitiativeID: kept.ID, Slug: "m", Title: "M", Position: 1}
	must(st.CreateMilestone(ctx, &m))
	task := domain.Task{MilestoneID: m.ID, Title: "T", Status: domain.StatusTodo, Position: 1}
	must(st.CreateTask(ctx, &task))
	wide := domain.Document{ProjectID: p.ID, Kind: domain.DocDesign, Slug: "wide", Title: "Wide"}
	must(st.CreateDocument(ctx, &wide))

	replace := func(kind domain.Kind, id int64, texts ...string) {
		t.Helper()
		chunks := make([]store.Chunk, len(texts))
		for i, text := range texts {
			chunks[i] = store.Chunk{Text: text, ContentHash: text}
		}
		must(st.ReplaceChunks(ctx, store.Owner{Kind: kind, ID: id}, chunks))
	}
	replace(domain.KindInitiative, kept.ID,
		"The quick brown fox is running in the park, and it runs to the store.",
		"See internal/store/sqlite/chunks.go for the search.",
		"the the the and of to a in is it",
	)
	replace(domain.KindMilestone, m.ID,
		"Set max_open_conns and max_idle_conns on the store.",
		"Released in v1.24.3, after v1.24 and Go 1.27.",
	)
	replace(domain.KindTask, task.ID,
		"Numbers: 42 1000 3.14 007 1e5 and 1E5.",
		"Exponents run on: 1e5x, 2e10abc, 9e9é.",
		"x marks the spot near 2e10 and abc",
		"repeat repeat repeat Repeat REPEATED repeating",
	)
	replace(domain.KindDocument, wide.ID,
		"Zebra ZEBRA zebras at the café, déjà vu in 日本語.",
		"A much longer chunk that mentions the store only once among a good many other words about "+
			"nothing in particular, so that its length counts against it when the hits are ranked.",
	)
	replace(domain.KindInitiative, gone.ID, "An archived store with a fox, 42 and repeat.")
	must(st.SetInitiativeArchived(ctx, gone.ID, time.Now()))
	return p.ID, kept.ID
}

func rankedTexts(t *testing.T, st store.Store, query string, f store.ChunkFilter, limit int) []rankedText {
	t.Helper()
	hits, err := st.KeywordSearch(t.Context(), query, f, limit)
	if err != nil {
		t.Fatalf("KeywordSearch(%q): %v", query, err)
	}
	out := make([]rankedText, len(hits))
	for i, h := range hits {
		out[i] = rankedText{h.Chunk.Owner, h.Chunk.Text, h.Score}
	}
	return out
}

func TestKeywordSearchRanksAsSQLiteDoes(t *testing.T) {
	t.Parallel()
	pg, _, _ := migratedStore(t)
	lite, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lite.Close() })
	liteProject, liteInitiative := seedKeywordStore(t, lite)
	project, initiative := seedKeywordStore(t, pg)
	if project != liteProject || initiative != liteInitiative {
		t.Fatalf("IDs differ: %d/%d and %d/%d", project, initiative, liteProject, liteInitiative)
	}

	filters := map[string]store.ChunkFilter{
		"all":        {ProjectID: project},
		"tasks":      {ProjectID: project, Kinds: []domain.Kind{domain.KindTask, domain.KindMilestone}},
		"initiative": {ProjectID: project, InitiativeID: initiative},
		"current":    {ProjectID: project, ExcludeArchived: true},
	}
	matching := []string{
		"the", "the and of", "a", "store", "Store STORE stores", "the search store",
		"internal/store/sqlite/chunks.go", "sqlite chunks go",
		"max_open_conns", "conns", "idle",
		"v1.24.3", "1.24", "24", "3", "v1", "27",
		"42", "1000", "3.14", "007", "1e5", "1E5", "1e5x", "2e10abc", "9e9é", "2e10", "abc", "x",
		"running", "run", "fox runs", "repeat", "repeating the store", "REPEATED",
		"zebra", "café", "déjà vu", "日本語",
	}
	missing := []string{"", "--", "nomatch", "e10abc", "5x", "sqlit", "internalstore"}
	for _, query := range append(slices.Clone(matching), missing...) {
		for name, f := range filters {
			for _, limit := range []int{0, 2} {
				want := rankedTexts(t, lite, query, f, limit)
				got := rankedTexts(t, pg, query, f, limit)
				if !slices.Equal(got, want) {
					t.Errorf("query %q, %s filter, limit %d:\n postgres %+v\n sqlite   %+v", query, name, limit, got, want)
				}
			}
		}
		found := len(rankedTexts(t, pg, query, filters["all"], 0)) > 0
		if found != slices.Contains(matching, query) {
			t.Errorf("query %q: found = %v", query, found)
		}
	}
}

func TestSearchWordsStayWhole(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	for _, word := range []string{
		"1e5", "1E5X", "1e5a", "01e1e1e", "12e34f", "9e9é", "1e5१", "123abc", "abc123", "0x1f", "007", "3rd",
		"v2", "e10", "the", "Running", "日本語", "über9", "१abc", "ǅ",
	} {
		if n := count(t, s, `SELECT cardinality(tsvector_to_array(to_tsvector('ralph_english'::regconfig, $1)))`,
			searchWord(word)); n != 1 {
			t.Errorf("%q is indexed as %d lexemes, want 1", word, n)
		}
	}
}

func chunkOwnerFixture(t *testing.T, s *Store) (projectID int64, owner store.Owner) {
	t.Helper()
	p := domain.Project{Slug: "p", Name: "P"}
	if err := s.CreateProject(t.Context(), &p); err != nil {
		t.Fatal(err)
	}
	d := domain.Document{ProjectID: p.ID, Kind: domain.DocDesign, Slug: "d", Title: "D"}
	if err := s.CreateDocument(t.Context(), &d); err != nil {
		t.Fatal(err)
	}
	return p.ID, store.Owner{Kind: domain.KindDocument, ID: d.ID}
}

func TestChunksPostgresCannotHoldAreInvalid(t *testing.T) {
	t.Parallel()
	s, _, _ := migratedStore(t)
	ctx := t.Context()
	projectID, owner := chunkOwnerFixture(t, s)
	kept := []store.Chunk{{Text: "kept", ContentHash: "h"}}
	if err := s.ReplaceChunks(ctx, owner, kept); err != nil {
		t.Fatal(err)
	}

	err := s.InTx(ctx, func(tx store.Store) error {
		for name, chunk := range map[string]store.Chunk{
			"NUL text":        {Text: "a\x00b", ContentHash: "h"},
			"invalid UTF-8":   {Text: "a\xffb", ContentHash: "h"},
			"NUL hash":        {Text: "a", ContentHash: "\x00"},
			"NUL model":       {Text: "a", ContentHash: "a", Model: "\x00", Embedding: []float32{1}},
			"NaN vector":      {Text: "a", ContentHash: "a", Model: "m", Embedding: []float32{float32(math.NaN())}},
			"oversize vector": {Text: "a", ContentHash: "a", Model: "m", Embedding: make([]float32, 16001)},
		} {
			if err := tx.ReplaceChunks(ctx, owner, []store.Chunk{chunk}); !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("%s: err = %v, want %v", name, err, domain.ErrInvalid)
			}
		}
		if err := tx.SetEmbedding(ctx, kept[0].ID, "m", []float32{float32(math.Inf(1))}); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("infinite vector: err = %v, want %v", err, domain.ErrInvalid)
		}
		// The transaction survives the refusals of the server.
		return tx.SetEmbedding(ctx, kept[0].ID, "m", []float32{2})
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.OwnerChunks(ctx, owner)
	if err != nil || len(got) != 1 || got[0].Text != "kept" || !slices.Equal(got[0].Embedding, []float32{2}) {
		t.Errorf("chunks = %+v, err %v", got, err)
	}

	if err := s.SetEmbedding(ctx, kept[0].ID, "\x00", []float32{1}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("SetEmbedding: err = %v, want %v", err, domain.ErrInvalid)
	}
	f := store.ChunkFilter{ProjectID: projectID}
	if _, err := s.SimilarChunks(ctx, "\x00", []float32{1}, f, 0); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("SimilarChunks: err = %v, want %v", err, domain.ErrInvalid)
	}
	if _, err := s.HasEmbeddedChunks(ctx, "\x00", f); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("HasEmbeddedChunks: err = %v, want %v", err, domain.ErrInvalid)
	}
	if _, err := s.StaleChunks(ctx, projectID, "\x00", 0); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("StaleChunks: err = %v, want %v", err, domain.ErrInvalid)
	}
	if _, err := s.CountStaleChunks(ctx, projectID, "\x00"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("CountStaleChunks: err = %v, want %v", err, domain.ErrInvalid)
	}
	if got, err := s.OwnerChunks(ctx, store.Owner{Kind: "\x00", ID: owner.ID}); err != nil || len(got) != 0 {
		t.Errorf("OwnerChunks of an unholdable kind = %+v, err %v", got, err)
	}
	f.Kinds = []domain.Kind{"\x00"}
	if got, err := s.KeywordSearch(ctx, "kept\x00\xff", f, 0); err != nil || len(got) != 0 {
		t.Errorf("KeywordSearch of an unholdable kind = %+v, err %v", got, err)
	}
	f.Kinds = []domain.Kind{"\x00", domain.KindDocument}
	if got, err := s.KeywordSearch(ctx, "kept\x00\xff", f, 0); err != nil || len(got) != 1 {
		t.Errorf("KeywordSearch = %+v, err %v", got, err)
	}
}

func TestReadTransactionKeepsItsSnapshotAndTakesNoLock(t *testing.T) {
	t.Parallel()
	s, url, schema := migratedStore(t)
	writer := openStore(t, url, schema, WithLockTimeout(time.Millisecond))
	err := s.inReadTx(t.Context(), func(tx *Store) error {
		before := count(t, tx, `SELECT COUNT(*) FROM projects`)
		if err := writer.CreateProject(t.Context(), &domain.Project{Slug: "late", Name: "Late"}); err != nil {
			t.Errorf("write during a read transaction: %v", err)
		}
		if got := count(t, tx, `SELECT COUNT(*) FROM projects`); got != before {
			t.Errorf("%d projects inside the read transaction, want %d", got, before)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
