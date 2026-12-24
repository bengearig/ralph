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
		return Result{Mode: ModeKeyword, Hits: toHits(similarity.BestPerOwner(scored, q.Limit))}, nil
	}
	return ix.vectorSearch(ctx, st, projectID, q, filter)
}

func (ix *Index) vectorSearch(ctx context.Context, st store.Store, projectID int64, q Query, filter store.ChunkFilter) (Result, error) {
	model := ix.Embedder.Model()
	embedded, err := st.HasEmbeddedChunks(ctx, model, filter)
	if err != nil {
		return Result{}, fmt.Errorf("look for embedded chunks: %w", err)
	}
	countPending := func() (int, error) {
		n, err := st.CountStaleChunks(ctx, projectID, model)
		if err != nil {
			return 0, fmt.Errorf("count unembedded chunks: %w", err)
		}
		return n, nil
	}
	if !embedded {
		pending, err := countPending()
		if err != nil {
			return Result{}, err
		}
		if pending > 0 {
			return Result{}, fmt.Errorf("%w %q; run %q", ErrNotIndexed, model, ix.reindexCommand())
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
	best, err := st.SimilarChunks(ctx, model, vecs[0], filter, q.Limit)
	if err != nil {
		return Result{}, fmt.Errorf("similarity search: %w", err)
	}
	pending, err := countPending()
	if err != nil {
		return Result{}, err
	}
	res := Result{Mode: ModeVector, Hits: toHits(best), Pending: pending}
	if pending > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf(
			"%d chunk(s) are not embedded yet and were not searched; run %q", pending, ix.reindexCommand()))
	}
	return res, nil
}

func (ix *Index) reindexCommand() string {
	if ix.ReindexCommand == "" {
		return names.Binary + " index"
	}
	return ix.ReindexCommand
}

func toHits(best []store.SimilarHit) []Hit {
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
