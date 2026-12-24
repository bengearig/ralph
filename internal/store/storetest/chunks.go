package storetest

import (
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

// chunkWorld is a project with an owner of each kind, plus a project-wide document.
type chunkWorld struct {
	project    domain.Project
	initiative domain.Initiative
	milestone  domain.Milestone
	task       domain.Task
	document   domain.Document
	wide       domain.Document
}

func newChunkWorld(t *testing.T, st store.Store) chunkWorld {
	t.Helper()
	w := chunkWorld{project: newProject(t, st)}
	w.initiative = newInitiative(t, st, w.project.ID)
	w.milestone = newMilestone(t, st, w.initiative.ID, 1)
	w.task = newTask(t, st, w.milestone.ID, 1)
	w.document = newDocument(t, st, w.project.ID, &w.initiative.ID)
	w.wide = newDocument(t, st, w.project.ID, nil)
	return w
}

func (w chunkWorld) owners() map[string]store.Owner {
	return map[string]store.Owner{
		"initiative": {Kind: domain.KindInitiative, ID: w.initiative.ID},
		"milestone":  {Kind: domain.KindMilestone, ID: w.milestone.ID},
		"task":       {Kind: domain.KindTask, ID: w.task.ID},
		"document":   {Kind: domain.KindDocument, ID: w.document.ID},
		"wide":       {Kind: domain.KindDocument, ID: w.wide.ID},
	}
}

func (w chunkWorld) filter() store.ChunkFilter { return store.ChunkFilter{ProjectID: w.project.ID} }

func textChunks(texts ...string) []store.Chunk {
	out := make([]store.Chunk, len(texts))
	for i, text := range texts {
		out[i] = store.Chunk{Text: text, ContentHash: "hash:" + text}
	}
	return out
}

func replaceChunks(t *testing.T, st store.Store, owner store.Owner, chunks []store.Chunk) []store.Chunk {
	t.Helper()
	noErr(t, "ReplaceChunks", st.ReplaceChunks(t.Context(), owner, chunks))
	return chunks
}

func ownerChunks(t *testing.T, st store.Store, owner store.Owner) []store.Chunk {
	t.Helper()
	list, err := st.OwnerChunks(t.Context(), owner)
	noErr(t, "OwnerChunks", err)
	return list
}

func chunkIDs(items []store.Chunk) []int64 {
	return idsOf(items, func(c store.Chunk) int64 { return c.ID })
}

func chunkTexts(items []store.Chunk) []string {
	out := make([]string, len(items))
	for i, c := range items {
		out[i] = c.Text
	}
	return out
}

func hitTexts(hits []store.KeywordHit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.Chunk.Text
	}
	return out
}

func wantTexts(t *testing.T, label string, got, want []string) {
	t.Helper()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", label, got, want)
	}
}

func keywordSearch(t *testing.T, st store.Store, query string, f store.ChunkFilter, limit int) []store.KeywordHit {
	t.Helper()
	hits, err := st.KeywordSearch(t.Context(), query, f, limit)
	noErr(t, "KeywordSearch", err)
	return hits
}

// embeddedChunks returns each owner's best chunk for a vector of length 1.
func embeddedChunks(t *testing.T, st store.Store, model string, f store.ChunkFilter) []store.Chunk {
	t.Helper()
	hits, err := st.SimilarChunks(t.Context(), model, []float32{1}, f, 0)
	noErr(t, "SimilarChunks", err)
	out := make([]store.Chunk, len(hits))
	for i, h := range hits {
		out[i] = h.Chunk
	}
	return out
}

func staleChunks(t *testing.T, st store.Store, projectID int64, model string, limit int) []store.Chunk {
	t.Helper()
	list, err := st.StaleChunks(t.Context(), projectID, model, limit)
	noErr(t, "StaleChunks", err)
	return list
}

func archiveInitiativeAndWide(t *testing.T, st store.Store, w chunkWorld) {
	t.Helper()
	noErr(t, "SetInitiativeArchived", st.SetInitiativeArchived(t.Context(), w.initiative.ID, archivedAt))
	noErr(t, "SetDocumentArchived", st.SetDocumentArchived(t.Context(), w.wide.ID, archivedAt))
}

type rankedHit struct {
	ID    int64
	Score float64
}

func ranked(t *testing.T, st store.Store, query string, f store.ChunkFilter, limit int) []rankedHit {
	t.Helper()
	hits := keywordSearch(t, st, query, f, limit)
	out := make([]rankedHit, len(hits))
	for i, h := range hits {
		out[i] = rankedHit{h.Chunk.ID, h.Score}
	}
	return out
}

// wantOutranks checks that the hits for the query hold both texts, better first
// and with the higher score.
func wantOutranks(t *testing.T, st store.Store, query string, f store.ChunkFilter, better, worse string) {
	t.Helper()
	hits := keywordSearch(t, st, query, f, 0)
	texts := hitTexts(hits)
	b, w := slices.Index(texts, better), slices.Index(texts, worse)
	if b < 0 || w < 0 {
		t.Fatalf("query %q found %q, want %q and %q", query, texts, better, worse)
	}
	if b > w || hits[b].Score <= hits[w].Score {
		t.Errorf("query %q: %q scores %v and %q scores %v, want the first higher and earlier",
			query, better, hits[b].Score, worse, hits[w].Score)
	}
}

var chunkCases = []Case{
	{
		Name:   "replace-stores-chunks-for-each-owner-kind",
		Covers: []string{"ReplaceChunks", "OwnerChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			for name, owner := range w.owners() {
				given := replaceChunks(t, st, owner, textChunks("first "+name, "second "+name, "third "+name))
				want := w.initiative.ID
				if name == "wide" {
					want = 0
				}
				got := ownerChunks(t, st, owner)
				if len(got) != 3 {
					t.Fatalf("%s: %d chunks, want 3", name, len(got))
				}
				for i, c := range got {
					if c.ID <= 0 || c.ID != given[i].ID {
						t.Errorf("%s chunk %d: ID %d, given chunk has %d", name, i, c.ID, given[i].ID)
					}
					if c.Owner != owner || c.InitiativeID != want || c.Seq != i || c.Text != given[i].Text ||
						c.ContentHash != given[i].ContentHash || c.Embedding != nil || c.Model != "" {
						t.Errorf("%s chunk %d = %+v", name, i, c)
					}
					if given[i].Owner != owner || given[i].InitiativeID != want {
						t.Errorf("%s: given chunk %d = %+v, want owner and initiative set", name, i, given[i])
					}
				}
			}
		},
	},
	{
		Name:   "replace-swaps-the-whole-set",
		Covers: []string{"ReplaceChunks", "OwnerChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owner := w.owners()["task"]
			other := w.owners()["milestone"]
			replaceChunks(t, st, owner, textChunks("alpha", "beta", "gamma"))
			replaceChunks(t, st, other, textChunks("untouched"))
			replaceChunks(t, st, owner, textChunks("delta", "alpha"))
			wantTexts(t, "task chunks", chunkTexts(ownerChunks(t, st, owner)), []string{"delta", "alpha"})
			if got := chunkTexts(ownerChunks(t, st, owner)); got[0] != "delta" || got[1] != "alpha" {
				t.Errorf("order = %q, want the given order", got)
			}
			wantTexts(t, "other owner", chunkTexts(ownerChunks(t, st, other)), []string{"untouched"})
			replaceChunks(t, st, owner, nil)
			if got := ownerChunks(t, st, owner); len(got) != 0 {
				t.Errorf("chunks after replacing with none = %d, want 0", len(got))
			}
		},
	},
	{
		Name:   "replace-rejects-unknown-owners-and-kinds",
		Covers: []string{"ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			for _, kind := range domain.Kinds() {
				err := st.ReplaceChunks(t.Context(), store.Owner{Kind: kind, ID: 9999}, textChunks("x"))
				wantErr(t, "unknown "+string(kind), err, store.ErrNotFound)
			}
			for _, kind := range []domain.Kind{domain.KindProject, domain.KindNote, domain.KindRepository, ""} {
				err := st.ReplaceChunks(t.Context(), store.Owner{Kind: kind, ID: w.project.ID}, textChunks("x"))
				wantErr(t, "kind "+string(kind), err, domain.ErrInvalid)
			}
		},
	},
	{
		Name:   "replace-reuses-embeddings-by-content-hash",
		Covers: []string{"ReplaceChunks", "SetEmbedding", "OwnerChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owner := w.owners()["document"]
			replaceChunks(t, st, owner, textChunks("keep me", "change me", "unembedded"))
			old := ownerChunks(t, st, owner)
			noErr(t, "SetEmbedding", st.SetEmbedding(t.Context(), old[0].ID, "m1", []float32{1, 2, 3}))
			noErr(t, "SetEmbedding", st.SetEmbedding(t.Context(), old[1].ID, "m1", []float32{4, 5, 6}))

			next := textChunks("unembedded", "changed", "keep me", "own")
			next[3].Model, next[3].Embedding = "m2", []float32{9, 8}
			replaceChunks(t, st, owner, next)

			got := ownerChunks(t, st, owner)
			if got[0].Embedding != nil || got[0].Model != "" {
				t.Errorf("unembedded twin = %+v, want no embedding", got[0])
			}
			if got[1].Embedding != nil || got[1].Model != "" {
				t.Errorf("changed text = %+v, want no embedding", got[1])
			}
			if got[2].Model != "m1" || !slices.Equal(got[2].Embedding, []float32{1, 2, 3}) {
				t.Errorf("embedded twin = %+v, want model m1 and its vector", got[2])
			}
			if got[3].Model != "m2" || !slices.Equal(got[3].Embedding, []float32{9, 8}) {
				t.Errorf("own embedding = %+v, want model m2 and its vector", got[3])
			}
			if next[2].Model != "m1" || !slices.Equal(next[2].Embedding, []float32{1, 2, 3}) {
				t.Errorf("given chunk = %+v, want the reused embedding", next[2])
			}
		},
	},
	{
		Name:   "set-embedding-round-trips-vectors-exactly",
		Covers: []string{"SetEmbedding", "OwnerChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owner := w.owners()["initiative"]
			replaceChunks(t, st, owner, textChunks("vector"))
			vec := []float32{-1.5, 0, 1e-30, -3.4e38, 0.1, 123456.79, 1}
			id := ownerChunks(t, st, owner)[0].ID
			noErr(t, "SetEmbedding", st.SetEmbedding(t.Context(), id, "model-x", vec))
			got := ownerChunks(t, st, owner)[0]
			if got.Model != "model-x" || !slices.Equal(got.Embedding, vec) {
				t.Errorf("chunk = %+v, want model-x and vector %v", got, vec)
			}
			noErr(t, "SetEmbedding again", st.SetEmbedding(t.Context(), id, "model-y", []float32{2}))
			got = ownerChunks(t, st, owner)[0]
			if got.Model != "model-y" || !slices.Equal(got.Embedding, []float32{2}) {
				t.Errorf("chunk = %+v, want model-y and the new vector", got)
			}
		},
	},
	{
		Name:   "set-embedding-rejects-empty-vectors-and-unknown-chunks",
		Covers: []string{"SetEmbedding", "OwnerChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owner := w.owners()["task"]
			replaceChunks(t, st, owner, textChunks("one"))
			id := ownerChunks(t, st, owner)[0].ID
			wantErr(t, "empty", st.SetEmbedding(t.Context(), id, "m", nil), domain.ErrInvalid)
			wantErr(t, "zero length", st.SetEmbedding(t.Context(), id, "m", []float32{}), domain.ErrInvalid)
			wantErr(t, "unknown", st.SetEmbedding(t.Context(), id+1000, "m", []float32{1}), store.ErrNotFound)
			if got := ownerChunks(t, st, owner)[0]; got.Embedding != nil {
				t.Errorf("rejected calls stored %+v", got)
			}
		},
	},
	{
		Name:   "stale-chunks-follow-the-model",
		Covers: []string{"StaleChunks", "CountStaleChunks", "SimilarChunks", "SetEmbedding", "ReplaceChunks", "OwnerChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			replaceChunks(t, st, w.owners()["task"], textChunks("none", "other", "current", "current too"))
			got := ownerChunks(t, st, w.owners()["task"])
			noErr(t, "other", st.SetEmbedding(t.Context(), got[1].ID, "old", []float32{1}))
			noErr(t, "current", st.SetEmbedding(t.Context(), got[2].ID, "new", []float32{2}))
			noErr(t, "current too", st.SetEmbedding(t.Context(), got[3].ID, "new", []float32{3}))

			n, err := st.CountStaleChunks(t.Context(), w.project.ID, "new")
			noErr(t, "CountStaleChunks", err)
			if n != 2 {
				t.Errorf("stale count = %d, want 2", n)
			}
			wantIDs(t, "stale", chunkIDs(staleChunks(t, st, w.project.ID, "new", 0)), []int64{got[0].ID, got[1].ID})
			wantIDs(t, "stale limit 1", chunkIDs(staleChunks(t, st, w.project.ID, "new", 1)), []int64{got[0].ID})
			wantIDs(t, "stale limit 5", chunkIDs(staleChunks(t, st, w.project.ID, "new", 5)), []int64{got[0].ID, got[1].ID})
			wantIDs(t, "embedded", chunkIDs(embeddedChunks(t, st, "new", w.filter())), []int64{got[2].ID})
			wantIDs(t, "embedded by old", chunkIDs(embeddedChunks(t, st, "old", w.filter())), []int64{got[1].ID})
			n, err = st.CountStaleChunks(t.Context(), w.project.ID, "unused")
			noErr(t, "CountStaleChunks unused", err)
			if n != 4 {
				t.Errorf("stale count for an unused model = %d, want 4", n)
			}
			for _, c := range ownerChunks(t, st, w.owners()["task"])[1:] {
				if len(c.Embedding) != 1 {
					t.Errorf("embedded chunk %d has vector %v", c.ID, c.Embedding)
				}
			}
		},
	},
	{
		Name:   "chunk-lists-are-scoped-to-the-project",
		Covers: []string{"StaleChunks", "CountStaleChunks", "SimilarChunks", "KeywordSearch", "ReplaceChunks", "SetEmbedding"},
		Run: func(t *testing.T, st store.Store) {
			a, b := newChunkWorld(t, st), newChunkWorld(t, st)
			for _, w := range []chunkWorld{a, b} {
				for _, owner := range w.owners() {
					replaceChunks(t, st, owner, textChunks("shared words here"))
					c := ownerChunks(t, st, owner)[0]
					noErr(t, "SetEmbedding", st.SetEmbedding(t.Context(), c.ID, "m", []float32{1}))
				}
			}
			for _, w := range []chunkWorld{a, b} {
				for label, got := range map[string][]store.Chunk{
					"stale":    staleChunks(t, st, w.project.ID, "other", 0),
					"embedded": embeddedChunks(t, st, "m", w.filter()),
				} {
					if len(got) != 5 {
						t.Errorf("%s chunks = %d, want 5", label, len(got))
					}
					for _, c := range got {
						if c.InitiativeID != 0 && c.InitiativeID != w.initiative.ID {
							t.Errorf("%s returned chunk %d of another project", label, c.ID)
						}
						if c.Owner.Kind == domain.KindDocument && c.Owner.ID != w.document.ID && c.Owner.ID != w.wide.ID {
							t.Errorf("%s returned chunk %d of another project's document", label, c.ID)
						}
					}
				}
				n, err := st.CountStaleChunks(t.Context(), w.project.ID, "other")
				noErr(t, "CountStaleChunks", err)
				if n != 5 {
					t.Errorf("stale count = %d, want 5", n)
				}
				hits := keywordSearch(t, st, "shared", w.filter(), 0)
				if len(hits) != 5 {
					t.Errorf("hits = %d, want 5", len(hits))
				}
				for _, h := range hits {
					if h.Chunk.InitiativeID != 0 && h.Chunk.InitiativeID != w.initiative.ID {
						t.Errorf("hit %d is of another project", h.Chunk.ID)
					}
				}
			}
		},
	},
	{
		Name:   "chunk-queries-require-a-project",
		Covers: []string{"StaleChunks", "CountStaleChunks", "KeywordSearch"},
		Run: func(t *testing.T, st store.Store) {
			_, err := st.StaleChunks(t.Context(), 0, "m", 0)
			wantErr(t, "StaleChunks", err, domain.ErrInvalid)
			_, err = st.CountStaleChunks(t.Context(), 0, "m")
			wantErr(t, "CountStaleChunks", err, domain.ErrInvalid)
			_, err = st.KeywordSearch(t.Context(), "word", store.ChunkFilter{}, 0)
			wantErr(t, "KeywordSearch", err, domain.ErrInvalid)
		},
	},
	{
		Name:   "chunk-filters-select-kinds-and-initiatives",
		Covers: []string{"SimilarChunks", "KeywordSearch", "ReplaceChunks", "SetEmbedding"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			other := newInitiative(t, st, w.project.ID)
			otherDoc := newDocument(t, st, w.project.ID, &other.ID)
			owners := w.owners()
			owners["other"] = store.Owner{Kind: domain.KindDocument, ID: otherDoc.ID}
			for name, owner := range owners {
				replaceChunks(t, st, owner, textChunks("filter "+name))
				c := ownerChunks(t, st, owner)[0]
				noErr(t, "SetEmbedding", st.SetEmbedding(t.Context(), c.ID, "m", []float32{1}))
			}
			cases := []struct {
				name string
				f    store.ChunkFilter
				want []string
			}{
				{"all", w.filter(), []string{"filter initiative", "filter milestone", "filter task", "filter document", "filter wide", "filter other"}},
				{"tasks", store.ChunkFilter{ProjectID: w.project.ID, Kinds: []domain.Kind{domain.KindTask}}, []string{"filter task"}},
				{"initiative and task", store.ChunkFilter{ProjectID: w.project.ID, Kinds: []domain.Kind{domain.KindInitiative, domain.KindTask}}, []string{"filter initiative", "filter task"}},
				{"documents", store.ChunkFilter{ProjectID: w.project.ID, Kinds: []domain.Kind{domain.KindDocument}}, []string{"filter document", "filter wide", "filter other"}},
				{"initiative", store.ChunkFilter{ProjectID: w.project.ID, InitiativeID: w.initiative.ID}, []string{"filter initiative", "filter milestone", "filter task", "filter document"}},
				{"other initiative", store.ChunkFilter{ProjectID: w.project.ID, InitiativeID: other.ID}, []string{"filter other"}},
				{"initiative documents", store.ChunkFilter{ProjectID: w.project.ID, InitiativeID: w.initiative.ID, Kinds: []domain.Kind{domain.KindDocument}}, []string{"filter document"}},
			}
			for _, tc := range cases {
				wantTexts(t, tc.name+" embedded", chunkTexts(embeddedChunks(t, st, "m", tc.f)), tc.want)
				wantTexts(t, tc.name+" search", hitTexts(keywordSearch(t, st, "filter", tc.f, 0)), tc.want)
			}
		},
	},
	{
		Name:   "exclude-archived-hides-archived-chunks",
		Covers: []string{"SimilarChunks", "KeywordSearch", "ReplaceChunks", "SetEmbedding"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			spare := newInitiative(t, st, w.project.ID)
			spareDoc := newDocument(t, st, w.project.ID, &spare.ID)
			owners := w.owners()
			owners["spare"] = store.Owner{Kind: domain.KindDocument, ID: spareDoc.ID}
			for name, owner := range owners {
				replaceChunks(t, st, owner, textChunks("archive "+name))
				c := ownerChunks(t, st, owner)[0]
				noErr(t, "SetEmbedding", st.SetEmbedding(t.Context(), c.ID, "m", []float32{1}))
			}
			archiveInitiativeAndWide(t, st, w)
			all := []string{"archive initiative", "archive milestone", "archive task", "archive document", "archive wide", "archive spare"}
			f := w.filter()
			f.ExcludeArchived = true
			wantTexts(t, "embedded excluding", chunkTexts(embeddedChunks(t, st, "m", f)), []string{"archive spare"})
			wantTexts(t, "search excluding", hitTexts(keywordSearch(t, st, "archive", f, 0)), []string{"archive spare"})
			f.ExcludeArchived = false
			wantTexts(t, "embedded including", chunkTexts(embeddedChunks(t, st, "m", f)), all)
			wantTexts(t, "search including", hitTexts(keywordSearch(t, st, "archive", f, 0)), all)

			noErr(t, "unarchive", st.SetInitiativeArchived(t.Context(), w.initiative.ID, domain.Initiative{}.ArchivedAt))
			noErr(t, "unarchive", st.SetDocumentArchived(t.Context(), w.wide.ID, domain.Document{}.ArchivedAt))
			f.ExcludeArchived = true
			wantTexts(t, "search after unarchive", hitTexts(keywordSearch(t, st, "archive", f, 0)), all)

			noErr(t, "archive document", st.SetDocumentArchived(t.Context(), w.document.ID, archivedAt))
			wantTexts(t, "archived initiative document", hitTexts(keywordSearch(t, st, "archive", f, 0)),
				[]string{"archive initiative", "archive milestone", "archive task", "archive wide", "archive spare"})
		},
	},
	{
		Name:   "keyword-search-stems-and-ranks-by-matching-words",
		Covers: []string{"KeywordSearch", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			replaceChunks(t, st, w.owners()["document"], textChunks(
				"the dog was running in the park",
				"zebra crossing near the harbour",
				"zebra crossing near the quartz harbour mountain",
				"nothing relevant at all",
			))
			hits := keywordSearch(t, st, "runs", w.filter(), 0)
			wantTexts(t, "stemmed", hitTexts(hits), []string{"the dog was running in the park"})
			hits = keywordSearch(t, st, "run", w.filter(), 0)
			wantTexts(t, "stemmed the other way", hitTexts(hits), []string{"the dog was running in the park"})

			hits = keywordSearch(t, st, "zebra quartz mountain", w.filter(), 0)
			if len(hits) != 2 {
				t.Fatalf("hits = %q, want two", hitTexts(hits))
			}
			if hits[0].Chunk.Text != "zebra crossing near the quartz harbour mountain" {
				t.Errorf("best hit = %q, want the chunk matching more words", hits[0].Chunk.Text)
			}
			if hits[0].Score <= hits[1].Score {
				t.Errorf("scores = %v, %v, want best first", hits[0].Score, hits[1].Score)
			}
			for _, h := range hits {
				if h.Score <= 0 {
					t.Errorf("score of %q = %v, want positive", h.Chunk.Text, h.Score)
				}
				if h.Chunk.ID == 0 || h.Chunk.Owner.Kind != domain.KindDocument || h.Chunk.Owner.ID != w.document.ID || h.Chunk.InitiativeID != w.initiative.ID {
					t.Errorf("hit chunk = %+v", h.Chunk)
				}
			}
		},
	},
	{
		Name:   "keyword-search-ignores-syntax-and-applies-the-limit",
		Covers: []string{"KeywordSearch", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			replaceChunks(t, st, w.owners()["task"], textChunks("alpha one", "alpha two", "alpha three", "AND NOT beta"))
			for _, q := range []string{"", "   ", "!!! ??? ---", `" OR * (`, "()", `"`, "NEAR(", "^ : -"} {
				if hits := keywordSearch(t, st, q, w.filter(), 0); len(hits) != 0 {
					t.Errorf("query %q found %q, want nothing", q, hitTexts(hits))
				}
			}
			if hits := keywordSearch(t, st, `alpha" OR "beta`, w.filter(), 0); len(hits) != 4 {
				t.Errorf("quoted query found %d, want 4", len(hits))
			}
			if hits := keywordSearch(t, st, "alpha", w.filter(), 0); len(hits) != 3 {
				t.Errorf("no limit found %d, want 3", len(hits))
			}
			if hits := keywordSearch(t, st, "alpha", w.filter(), 2); len(hits) != 2 {
				t.Errorf("limit 2 found %d, want 2", len(hits))
			}
		},
	},
	{
		Name:   "keyword-scores-ignore-other-projects",
		Covers: []string{"KeywordSearch", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			a, b := newChunkWorld(t, st), newChunkWorld(t, st)
			replaceChunks(t, st, a.owners()["task"], textChunks(
				"apple banana",
				"apple apple cherry",
				"banana in a somewhat longer chunk about nothing much",
			))
			replaceChunks(t, st, a.owners()["document"], textChunks("cherry", "cherry pie", "unrelated"))

			const query = "apple banana cherry"
			type search struct {
				query string
				limit int
			}
			searches := []search{{query, 0}, {query, 2}, {"apple", 0}, {"banana", 0}, {"cherry", 0}}
			before := make([][]rankedHit, len(searches))
			for i, s := range searches {
				before[i] = ranked(t, st, s.query, a.filter(), s.limit)
				if len(before[i]) == 0 {
					t.Fatalf("query %q found nothing", s.query)
				}
			}
			unchanged := func(label string) {
				t.Helper()
				for i, s := range searches {
					if got := ranked(t, st, s.query, a.filter(), s.limit); !slices.Equal(got, before[i]) {
						t.Errorf("%s: query %q limit %d = %v, want %v", label, s.query, s.limit, got, before[i])
					}
				}
			}

			long := strings.Repeat("lorem ipsum dolor sit amet ", 400)
			replaceChunks(t, st, b.owners()["task"], textChunks("apple", "apple banana", "apple cherry", long))
			replaceChunks(t, st, b.owners()["wide"], textChunks(long+" banana", "apple again"))
			unchanged("after the other project adds chunks")
			replaceChunks(t, st, b.owners()["task"], textChunks("cherry cherry cherry", long+long, "banana"))
			unchanged("after the other project changes chunks")
			replaceChunks(t, st, b.owners()["task"], nil)
			noErr(t, "DeleteDocument", st.DeleteDocument(t.Context(), b.wide.ID))
			unchanged("after the other project removes chunks")
		},
	},
	{
		Name:   "keyword-search-favours-rare-repeated-and-concentrated-words",
		Covers: []string{"KeywordSearch", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			// The common word comes first, so that ID order alone would rank it first.
			replaceChunks(t, st, w.owners()["task"], textChunks(
				"mango basket",
				"apple basket",
				"mango orchard",
				"mango harvest",
				"mango market",
			))
			wantOutranks(t, st, "apple mango", w.filter(), "apple basket", "mango basket")

			replaceChunks(t, st, w.owners()["document"], textChunks(
				"walrus sleeps on the cold ice",
				"walrus walrus on the cold ice",
			))
			wantOutranks(t, st, "walrus", w.filter(), "walrus walrus on the cold ice", "walrus sleeps on the cold ice")

			long := "falcon seen over the hills and far away beyond the river"
			replaceChunks(t, st, w.owners()["milestone"], textChunks(long, "falcon seen"))
			wantOutranks(t, st, "falcon", w.filter(), "falcon seen", long)
		},
	},
	{
		Name:   "keyword-scores-do-not-change-with-the-filter",
		Covers: []string{"KeywordSearch", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			other := newInitiative(t, st, w.project.ID)
			otherDoc := newDocument(t, st, w.project.ID, &other.ID)
			replaceChunks(t, st, w.owners()["task"], textChunks("otter river"))
			replaceChunks(t, st, w.owners()["wide"], textChunks("otter otter pond with a longer description"))
			replaceChunks(t, st, store.Owner{Kind: domain.KindDocument, ID: otherDoc.ID}, textChunks("otter", "heron"))
			noErr(t, "SetInitiativeArchived", st.SetInitiativeArchived(t.Context(), other.ID, archivedAt))

			all := map[int64]float64{}
			for _, h := range ranked(t, st, "otter river", w.filter(), 0) {
				all[h.ID] = h.Score
			}
			for name, f := range map[string]store.ChunkFilter{
				"kinds":      {ProjectID: w.project.ID, Kinds: []domain.Kind{domain.KindTask}},
				"initiative": {ProjectID: w.project.ID, InitiativeID: w.initiative.ID},
				"archived":   {ProjectID: w.project.ID, ExcludeArchived: true},
			} {
				got := ranked(t, st, "otter river", f, 0)
				if len(got) == 0 || len(got) >= len(all) {
					t.Fatalf("%s filter found %d of %d hits, want some but not all", name, len(got), len(all))
				}
				for _, h := range got {
					if h.Score != all[h.ID] {
						t.Errorf("%s filter: chunk %d scores %v, want %v", name, h.ID, h.Score, all[h.ID])
					}
				}
			}
		},
	},
	{
		Name:   "deleting-an-owner-deletes-its-chunks",
		Covers: []string{"DeleteTask", "DeleteMilestone", "DeleteInitiative", "DeleteDocument", "OwnerChunks", "KeywordSearch", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owners := w.owners()
			for name, owner := range owners {
				replaceChunks(t, st, owner, textChunks("gone "+name+" marker"))
			}
			check := func(label string, want ...string) {
				t.Helper()
				wantTexts(t, label, hitTexts(keywordSearch(t, st, "marker", w.filter(), 0)), want)
			}
			check("before", "gone initiative marker", "gone milestone marker", "gone task marker", "gone document marker", "gone wide marker")

			noErr(t, "DeleteDocument", st.DeleteDocument(t.Context(), w.wide.ID))
			check("after document", "gone initiative marker", "gone milestone marker", "gone task marker", "gone document marker")
			if got := ownerChunks(t, st, owners["wide"]); len(got) != 0 {
				t.Errorf("deleted document keeps %d chunks", len(got))
			}
			noErr(t, "DeleteTask", st.DeleteTask(t.Context(), w.task.ID))
			check("after task", "gone initiative marker", "gone milestone marker", "gone document marker")
			noErr(t, "DeleteMilestone", st.DeleteMilestone(t.Context(), w.milestone.ID))
			check("after milestone", "gone initiative marker", "gone document marker")
			noErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), w.initiative.ID))
			check("after initiative")
			for name, owner := range owners {
				if got := ownerChunks(t, st, owner); len(got) != 0 {
					t.Errorf("%s keeps %d chunks", name, len(got))
				}
			}
		},
	},
	{
		Name:   "milestone-and-initiative-deletes-cascade-to-chunks",
		Covers: []string{"DeleteMilestone", "DeleteInitiative", "KeywordSearch", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			for _, name := range []string{"task", "document"} {
				replaceChunks(t, st, w.owners()[name], textChunks("cascade "+name))
			}
			noErr(t, "DeleteMilestone", st.DeleteMilestone(t.Context(), w.milestone.ID))
			wantTexts(t, "after milestone", hitTexts(keywordSearch(t, st, "cascade", w.filter(), 0)), []string{"cascade document"})
			noErr(t, "DeleteInitiative", st.DeleteInitiative(t.Context(), w.initiative.ID))
			if hits := keywordSearch(t, st, "cascade", w.filter(), 0); len(hits) != 0 {
				t.Errorf("hits after initiative delete = %q", hitTexts(hits))
			}
		},
	},
	{
		Name:   "moving-a-document-updates-its-chunks-initiative",
		Covers: []string{"SetDocumentScope", "OwnerChunks", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owner := w.owners()["wide"]
			replaceChunks(t, st, owner, textChunks("moving"))
			noErr(t, "SetDocumentScope", st.SetDocumentScope(t.Context(), w.wide.ID, &w.initiative.ID, nil, ""))
			if got := ownerChunks(t, st, owner)[0]; got.InitiativeID != w.initiative.ID {
				t.Errorf("InitiativeID = %d, want %d", got.InitiativeID, w.initiative.ID)
			}
			noErr(t, "SetDocumentScope", st.SetDocumentScope(t.Context(), w.wide.ID, nil, nil, ""))
			if got := ownerChunks(t, st, owner)[0]; got.InitiativeID != 0 {
				t.Errorf("InitiativeID = %d, want 0", got.InitiativeID)
			}
		},
	},
	{
		Name:   "rollback-restores-the-earlier-chunks",
		Covers: []string{"InTx", "ReplaceChunks", "OwnerChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			owner := w.owners()["milestone"]
			replaceChunks(t, st, owner, textChunks("before one", "before two"))
			before := ownerChunks(t, st, owner)
			err := st.InTx(t.Context(), func(tx store.Store) error {
				if err := tx.ReplaceChunks(t.Context(), owner, textChunks("inside")); err != nil {
					return err
				}
				return errSentinel
			})
			wantErr(t, "InTx", err, errSentinel)
			after := ownerChunks(t, st, owner)
			if len(after) != len(before) {
				t.Fatalf("chunks = %q, want %q", chunkTexts(after), chunkTexts(before))
			}
			for i := range before {
				sameValue(t, "chunk", after[i], before[i])
			}
			wantTexts(t, "search", hitTexts(keywordSearch(t, st, "inside", w.filter(), 0)), nil)
		},
	},
}
