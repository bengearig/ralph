package storetest

import (
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const similarModel = "m"

// vectorChunk is a chunk already embedded by similarModel.
func vectorChunk(text string, vec ...float32) store.Chunk {
	return store.Chunk{Text: text, ContentHash: "hash:" + text, Model: similarModel, Embedding: vec}
}

func similarChunks(t *testing.T, st store.Store, query []float32, f store.ChunkFilter, limit int) []store.SimilarHit {
	t.Helper()
	hits, err := st.SimilarChunks(t.Context(), similarModel, query, f, limit)
	noErr(t, "SimilarChunks", err)
	if hits == nil {
		t.Fatal("SimilarChunks = nil, want a non-nil list")
	}
	return hits
}

func similarTexts(hits []store.SimilarHit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.Chunk.Text
	}
	return out
}

func wantSimilar(t *testing.T, label string, hits []store.SimilarHit, want ...string) {
	t.Helper()
	if got := similarTexts(hits); !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", label, got, want)
	}
}

func hasEmbedded(t *testing.T, st store.Store, model string, f store.ChunkFilter) bool {
	t.Helper()
	found, err := st.HasEmbeddedChunks(t.Context(), model, f)
	noErr(t, "HasEmbeddedChunks", err)
	return found
}

var similarityCases = []Case{
	{
		Name:   "returns-each-owners-best-chunk-best-first",
		Covers: []string{"SimilarChunks", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			o := w.owners()
			replaceChunks(t, st, o["task"], []store.Chunk{
				vectorChunk("task far", 0, 1), vectorChunk("task best", 1, 0), vectorChunk("task near", 1, 1),
			})
			replaceChunks(t, st, o["document"], []store.Chunk{vectorChunk("document", 4, 3), vectorChunk("document far", -1, 0)})
			replaceChunks(t, st, o["wide"], []store.Chunk{vectorChunk("wide", 3, 4)})
			replaceChunks(t, st, o["milestone"], []store.Chunk{vectorChunk("milestone", -1, 0)})

			hits := similarChunks(t, st, []float32{2, 0}, w.filter(), 0)
			wantSimilar(t, "hits", hits, "task best", "document", "wide", "milestone")
			for i, want := range []float64{1, 0.8, 0.6, -1} {
				if i < len(hits) && math.Abs(hits[i].Score-want) > 1e-9 {
					t.Errorf("score of %q = %v, want %v", hits[i].Chunk.Text, hits[i].Score, want)
				}
			}
			if len(hits) == 0 {
				return
			}
			c := hits[0].Chunk
			stored := ownerChunks(t, st, o["task"])[1]
			if c.ID != stored.ID || c.Owner != o["task"] || c.InitiativeID != w.initiative.ID || c.Seq != 1 ||
				c.ContentHash != "hash:task best" || c.Model != similarModel || c.Embedding != nil {
				t.Errorf("chunk = %+v, want the stored one without its embedding", c)
			}
		},
	},
	{
		Name:   "applies-the-limit-to-owners",
		Covers: []string{"SimilarChunks", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			o := w.owners()
			// One owner holds more near chunks than a search would read first.
			var near []store.Chunk
			for i := range 60 {
				near = append(near, vectorChunk(fmt.Sprintf("near %02d", i), 100, float32(i)))
			}
			replaceChunks(t, st, o["task"], near)
			replaceChunks(t, st, o["document"], []store.Chunk{vectorChunk("document", 1, 2)})
			replaceChunks(t, st, o["wide"], []store.Chunk{vectorChunk("wide", 1, 3)})

			query := []float32{1, 0}
			wantSimilar(t, "limit 1", similarChunks(t, st, query, w.filter(), 1), "near 00")
			wantSimilar(t, "limit 2", similarChunks(t, st, query, w.filter(), 2), "near 00", "document")
			wantSimilar(t, "limit 3", similarChunks(t, st, query, w.filter(), 3), "near 00", "document", "wide")
			wantSimilar(t, "limit 9", similarChunks(t, st, query, w.filter(), 9), "near 00", "document", "wide")
			wantSimilar(t, "huge limit", similarChunks(t, st, query, w.filter(), math.MaxInt), "near 00", "document", "wide")
		},
	},
	{
		Name:   "breaks-ties-by-owner-kind-and-id-then-chunk-id",
		Covers: []string{"SimilarChunks", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			o := w.owners()
			// More equal chunks than a search would read first, the winners stored last.
			for _, name := range []string{"task", "milestone", "initiative", "wide", "document"} {
				var tied []store.Chunk
				for i := range 20 {
					tied = append(tied, vectorChunk(fmt.Sprintf("%s %02d", name, i), 1, 1))
				}
				replaceChunks(t, st, o[name], tied)
			}
			// The document is older than the project-wide one, so its ID is lower.
			want := []string{"document 00", "wide 00", "initiative 00", "milestone 00", "task 00"}
			for _, query := range [][]float32{{1, 1}, {1, 0}} {
				for limit := range len(want) + 1 {
					n := limit
					if n == 0 {
						n = len(want)
					}
					wantSimilar(t, fmt.Sprintf("query %v limit %d", query, limit),
						similarChunks(t, st, query, w.filter(), limit), want[:n]...)
				}
			}
		},
	},
	{
		Name:   "skips-other-models-other-lengths-and-unembedded-chunks",
		Covers: []string{"SimilarChunks", "HasEmbeddedChunks", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			o := w.owners()
			other := vectorChunk("other model", 1, 0)
			other.Model = "other"
			replaceChunks(t, st, o["task"], []store.Chunk{vectorChunk("shorter", 1), vectorChunk("longer", 1, 0, 0), other})
			replaceChunks(t, st, o["document"], textChunks("unembedded"))
			replaceChunks(t, st, o["wide"], []store.Chunk{vectorChunk("fits", 0, 1)})

			wantSimilar(t, "two", similarChunks(t, st, []float32{1, 0}, w.filter(), 5), "fits")
			wantSimilar(t, "one", similarChunks(t, st, []float32{1}, w.filter(), 5), "shorter")
			wantSimilar(t, "three", similarChunks(t, st, []float32{1, 0, 0}, w.filter(), 0), "longer")
			wantSimilar(t, "unused length", similarChunks(t, st, []float32{1, 0, 0, 0}, w.filter(), 5))
			wantSimilar(t, "longer than any index takes", similarChunks(t, st, append(make([]float32, 16000), 1), w.filter(), 5))
			hits, err := st.SimilarChunks(t.Context(), "unused", []float32{1, 0}, w.filter(), 5)
			noErr(t, "SimilarChunks", err)
			wantSimilar(t, "unused model", hits)

			if !hasEmbedded(t, st, similarModel, w.filter()) || !hasEmbedded(t, st, "other", w.filter()) {
				t.Error("HasEmbeddedChunks = false for a model with chunks")
			}
			if hasEmbedded(t, st, "unused", w.filter()) || hasEmbedded(t, st, "", w.filter()) {
				t.Error("HasEmbeddedChunks = true for a model without chunks")
			}
		},
	},
	{
		Name:   "scores-zero-vectors-as-unrelated",
		Covers: []string{"SimilarChunks", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			o := w.owners()
			var opposed []store.Chunk
			for i := range 50 {
				opposed = append(opposed, vectorChunk(fmt.Sprintf("opposed %02d", i), -1, float32(i)/100))
			}
			replaceChunks(t, st, o["document"], opposed)
			replaceChunks(t, st, o["task"], []store.Chunk{vectorChunk("zero", 0, 0)})

			hits := similarChunks(t, st, []float32{1, 0}, w.filter(), 1)
			wantSimilar(t, "best", hits, "zero")
			if len(hits) == 1 && hits[0].Score != 0 {
				t.Errorf("score = %v, want 0", hits[0].Score)
			}
			wantSimilar(t, "zero query", similarChunks(t, st, []float32{0, 0}, w.filter(), 0), "opposed 00", "zero")
		},
	},
	{
		Name:   "filters-by-project-kind-initiative-and-archived",
		Covers: []string{"SimilarChunks", "HasEmbeddedChunks", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w, elsewhere := newChunkWorld(t, st), newChunkWorld(t, st)
			spare := newInitiative(t, st, w.project.ID)
			spareDoc := newDocument(t, st, w.project.ID, &spare.ID)
			owners := w.owners()
			owners["spare"] = store.Owner{Kind: domain.KindDocument, ID: spareDoc.ID}
			for name, owner := range owners {
				replaceChunks(t, st, owner, []store.Chunk{vectorChunk(name, 1)})
			}
			for name, owner := range elsewhere.owners() {
				replaceChunks(t, st, owner, []store.Chunk{vectorChunk("elsewhere "+name, 1)})
			}
			all := []string{"initiative", "milestone", "task", "document", "wide", "spare"}
			p := w.project.ID
			check := func(label string, f store.ChunkFilter, want ...string) {
				t.Helper()
				wantTexts(t, label, similarTexts(similarChunks(t, st, []float32{1}, f, 0)), slices.Clone(want))
				wantTexts(t, label+" with a limit", similarTexts(similarChunks(t, st, []float32{1}, f, len(all))), slices.Clone(want))
				if got := hasEmbedded(t, st, similarModel, f); got != (len(want) > 0) {
					t.Errorf("%s: HasEmbeddedChunks = %v", label, got)
				}
			}
			check("project", w.filter(), all...)
			check("kinds", store.ChunkFilter{ProjectID: p, Kinds: []domain.Kind{domain.KindInitiative, domain.KindTask}}, "initiative", "task")
			check("initiative", store.ChunkFilter{ProjectID: p, InitiativeID: w.initiative.ID}, "initiative", "milestone", "task", "document")
			check("initiative and kind", store.ChunkFilter{ProjectID: p, InitiativeID: w.initiative.ID, Kinds: []domain.Kind{domain.KindDocument}}, "document")
			check("another project's initiative", store.ChunkFilter{ProjectID: p, InitiativeID: elsewhere.initiative.ID})

			current := store.ChunkFilter{ProjectID: p, ExcludeArchived: true}
			check("nothing archived", current, all...)
			archiveInitiativeAndWide(t, st, w)
			check("archived", current, "spare")
			check("archived included", w.filter(), all...)
			check("only archived", store.ChunkFilter{ProjectID: p, InitiativeID: w.initiative.ID, ExcludeArchived: true})
			noErr(t, "unarchive", st.SetInitiativeArchived(t.Context(), w.initiative.ID, domain.Initiative{}.ArchivedAt))
			noErr(t, "archive document", st.SetDocumentArchived(t.Context(), w.document.ID, archivedAt))
			check("archived documents", current, "initiative", "milestone", "task", "spare")
		},
	},
	{
		Name:   "rejects-bad-arguments",
		Covers: []string{"SimilarChunks", "HasEmbeddedChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			search := func(query []float32, f store.ChunkFilter, limit int) error {
				_, err := st.SimilarChunks(t.Context(), similarModel, query, f, limit)
				return err
			}
			wantErr(t, "no project", search([]float32{1}, store.ChunkFilter{}, 1), domain.ErrInvalid)
			wantErr(t, "negative limit", search([]float32{1}, w.filter(), -1), domain.ErrInvalid)
			wantErr(t, "empty query", search(nil, w.filter(), 1), domain.ErrInvalid)
			wantErr(t, "NaN", search([]float32{float32(math.NaN())}, w.filter(), 1), domain.ErrInvalid)
			wantErr(t, "infinity", search([]float32{float32(math.Inf(1))}, w.filter(), 0), domain.ErrInvalid)
			_, err := st.HasEmbeddedChunks(t.Context(), similarModel, store.ChunkFilter{})
			wantErr(t, "HasEmbeddedChunks", err, domain.ErrInvalid)
			wantSimilar(t, "empty store", similarChunks(t, st, []float32{1}, w.filter(), 3))
			if hasEmbedded(t, st, similarModel, w.filter()) {
				t.Error("HasEmbeddedChunks = true without chunks")
			}
		},
	},
	{
		Name:   "sees-the-writes-of-its-transaction",
		Covers: []string{"SimilarChunks", "HasEmbeddedChunks", "InTx", "ReplaceChunks"},
		Run: func(t *testing.T, st store.Store) {
			w := newChunkWorld(t, st)
			err := st.InTx(t.Context(), func(tx store.Store) error {
				replaceChunks(t, tx, w.owners()["task"], []store.Chunk{vectorChunk("pending", 1)})
				wantSimilar(t, "inside", similarChunks(t, tx, []float32{1}, w.filter(), 1), "pending")
				if !hasEmbedded(t, tx, similarModel, w.filter()) {
					t.Error("HasEmbeddedChunks inside = false")
				}
				return errSentinel
			})
			wantErr(t, "InTx", err, errSentinel)
			wantSimilar(t, "after rollback", similarChunks(t, st, []float32{1}, w.filter(), 1))
		},
	},
}
