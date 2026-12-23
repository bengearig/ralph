package search

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
)

// The modes a search runs in.
const (
	ModeVector  = "vector"
	ModeKeyword = "keyword"
)

const (
	defaultLimit = 10
	snippetRunes = 280
	// keywordOverfetch is how many keyword hits are read per wanted owner, so
	// that owners with several matching chunks still fill the limit.
	keywordOverfetch = 5
)

// ErrNotIndexed means chunks exist but none is embedded for the model.
var ErrNotIndexed = errors.New("nothing is embedded for the configured model")

// Query is a search request. A Limit below 1 means 10.
type Query struct {
	Text            string
	Kinds           []domain.Kind
	InitiativeID    int64
	Limit           int
	IncludeArchived bool
}

// Hit is the best chunk of one owner.
type Hit struct {
	Owner        store.Owner
	InitiativeID int64
	Score        float64
	Snippet      string
}

// Result is the outcome of a search. Pending counts chunks that were not
// searched because they are not embedded yet.
type Result struct {
	Mode     string
	Hits     []Hit
	Pending  int
	Warnings []string
}

// Search finds the owners whose text best matches the query: by embedding
// similarity when an embedder is set, by keywords when embeddings are off. An
// embedder failure is an error, never a keyword fallback.
func (ix *Index) Search(ctx context.Context, st store.Store, projectID int64, q Query) (Result, error) {
	if q.Limit < 1 {
		q.Limit = defaultLimit
	}
	filter := store.ChunkFilter{
		ProjectID:       projectID,
		Kinds:           q.Kinds,
		InitiativeID:    q.InitiativeID,
		ExcludeArchived: !q.IncludeArchived,
	}
	if ix.Embedder == nil {
		hits, err := st.KeywordSearch(ctx, q.Text, filter, min(q.Limit, math.MaxInt/keywordOverfetch)*keywordOverfetch)
		if err != nil {
			return Result{}, fmt.Errorf("keyword search: %w", err)
		}
		scored := make([]scoredChunk, len(hits))
		for i, h := range hits {
			scored[i] = scoredChunk{h.Chunk, h.Score}
		}
		return Result{Mode: ModeKeyword, Hits: bestPerOwner(scored, q.Limit)}, nil
	}
	return ix.vectorSearch(ctx, st, projectID, q, filter)
}

func (ix *Index) vectorSearch(ctx context.Context, st store.Store, projectID int64, q Query, filter store.ChunkFilter) (Result, error) {
	model := ix.Embedder.Model()
	candidates, err := st.EmbeddedChunks(ctx, model, filter)
	if err != nil {
		return Result{}, fmt.Errorf("load embedded chunks: %w", err)
	}
	pending, err := st.CountStaleChunks(ctx, projectID, model)
	if err != nil {
		return Result{}, fmt.Errorf("count unembedded chunks: %w", err)
	}
	if len(candidates) == 0 {
		if pending > 0 {
			return Result{}, fmt.Errorf("%w %q; run \"%s index\"", ErrNotIndexed, model, names.Binary)
		}
		return Result{Mode: ModeVector, Hits: []Hit{}}, nil
	}

	embedCtx := ctx
	if ix.Timeout > 0 {
		var cancel context.CancelFunc
		embedCtx, cancel = context.WithTimeout(ctx, ix.Timeout)
		defer cancel()
	}
	vecs, err := ix.Embedder.Embed(embedCtx, embed.Query, []string{q.Text})
	if err == nil && len(vecs) != 1 {
		err = fmt.Errorf("embedder returned %d vectors for 1 text", len(vecs))
	}
	if err != nil {
		// A cancelled caller says nothing about the embedder.
		if ctx.Err() == nil && !errors.Is(err, embed.ErrUnavailable) {
			err = fmt.Errorf("%w: %w", embed.ErrUnavailable, err)
		}
		return Result{}, fmt.Errorf("embedding the query: %w", err)
	}
	qv := vecs[0]
	scored := make([]scoredChunk, 0, len(candidates))
	for _, c := range candidates {
		if len(c.Embedding) != len(qv) {
			continue
		}
		scored = append(scored, scoredChunk{c, Cosine(qv, c.Embedding)})
	}
	res := Result{Mode: ModeVector, Hits: bestPerOwner(scored, q.Limit), Pending: pending}
	if pending > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf(
			"%d chunk(s) are not embedded yet and were not searched; run \"%s index\"", pending, names.Binary))
	}
	return res, nil
}

type scoredChunk struct {
	chunk store.Chunk
	score float64
}

// bestPerOwner keeps each owner's best chunk, ordered by score descending,
// then kind, then ID, and cuts the list at limit.
func bestPerOwner(scored []scoredChunk, limit int) []Hit {
	best := map[store.Owner]scoredChunk{}
	for _, s := range scored {
		if cur, ok := best[s.chunk.Owner]; !ok || s.score > cur.score {
			best[s.chunk.Owner] = s
		}
	}
	hits := make([]Hit, 0, len(best))
	for _, s := range best {
		hits = append(hits, Hit{
			Owner:        s.chunk.Owner,
			InitiativeID: s.chunk.InitiativeID,
			Score:        s.score,
			Snippet:      snippet(s.chunk.Text),
		})
	}
	sort.Slice(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.Owner.Kind != b.Owner.Kind {
			return a.Owner.Kind < b.Owner.Kind
		}
		return a.Owner.ID < b.Owner.ID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func snippet(s string) string {
	r := []rune(s)
	if len(r) <= snippetRunes {
		return s
	}
	return string(r[:snippetRunes-1]) + "…"
}

// Cosine returns the cosine similarity of a and b over their common length, or
// 0 when either has zero magnitude.
func Cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := 0; i < len(a) && i < len(b); i++ {
		x, y := float64(a[i]), float64(b[i])
		dot += x * y
		na += x * x
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
