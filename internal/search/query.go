package search

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/similarity"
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
		scored := make([]store.SimilarHit, len(hits))
		for i, h := range hits {
			scored[i] = store.SimilarHit(h)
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
	scored := make([]store.SimilarHit, 0, len(candidates))
	for _, c := range candidates {
		if len(c.Embedding) != len(qv) {
			continue
		}
		scored = append(scored, store.SimilarHit{Chunk: c, Score: similarity.Cosine(qv, c.Embedding)})
	}
	res := Result{Mode: ModeVector, Hits: bestPerOwner(scored, q.Limit), Pending: pending}
	if pending > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf(
			"%d chunk(s) are not embedded yet and were not searched; run \"%s index\"", pending, names.Binary))
	}
	return res, nil
}

// bestPerOwner is each owner's best chunk as a hit, cut at limit.
func bestPerOwner(scored []store.SimilarHit, limit int) []Hit {
	best := similarity.BestPerOwner(scored, limit)
	hits := make([]Hit, len(best))
	for i, s := range best {
		hits[i] = Hit{
			Owner:        s.Chunk.Owner,
			InitiativeID: s.Chunk.InitiativeID,
			Score:        s.Score,
			Snippet:      snippet(s.Chunk.Text),
		}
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
