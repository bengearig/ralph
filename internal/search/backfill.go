package search

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/store"
)

const defaultBackfillBatch = 32

// BackfillResult reports what a Backfill embedded and what is still stale.
type BackfillResult struct {
	Embedded  int
	Remaining int
}

// Backfill embeds the project's stale chunks, batch at a time, one embedding
// call and one transaction per batch. A batch below 1 means 32. progress, when
// set, is called after each batch with the chunks embedded so far and the stale
// total at the start. It stops at the first error and returns the partial
// result with it.
func (ix *Index) Backfill(ctx context.Context, st store.Store, projectID int64, batch int, progress func(done, total int)) (BackfillResult, error) {
	var res BackfillResult
	if ix.Embedder == nil {
		return res, fmt.Errorf("%w: embeddings.provider is none", embed.ErrUnavailable)
	}
	if batch < 1 {
		batch = defaultBackfillBatch
	}
	model := ix.Embedder.Model()
	total, err := st.CountStaleChunks(ctx, projectID, model)
	if err != nil {
		return res, fmt.Errorf("count stale chunks: %w", err)
	}
	loopErr := ix.backfillBatches(ctx, st, projectID, model, batch, total, progress, &res)
	// The recount must survive a canceled ctx so the partial result is accurate.
	remaining, err := st.CountStaleChunks(context.WithoutCancel(ctx), projectID, model)
	if err != nil {
		if loopErr != nil {
			return res, loopErr
		}
		return res, fmt.Errorf("count stale chunks: %w", err)
	}
	res.Remaining = remaining
	return res, loopErr
}

func (ix *Index) backfillBatches(ctx context.Context, st store.Store, projectID int64, model string, batch, total int, progress func(done, total int), res *BackfillResult) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunks, err := st.StaleChunks(ctx, projectID, model, batch)
		if err != nil {
			return fmt.Errorf("load stale chunks: %w", err)
		}
		if len(chunks) == 0 {
			return nil
		}
		n, err := ix.embedChunks(ctx, st, model, chunks)
		if err != nil {
			return err
		}
		res.Embedded += n
		if progress != nil {
			progress(res.Embedded, total)
		}
	}
}

func (ix *Index) embedChunks(ctx context.Context, st store.Store, model string, chunks []store.Chunk) (int, error) {
	texts := make([]string, len(chunks))
	for i, c := range chunks {
		texts[i] = c.Text
	}
	embedCtx := ctx
	if ix.Timeout > 0 {
		var cancel context.CancelFunc
		embedCtx, cancel = context.WithTimeout(ctx, ix.Timeout)
		defer cancel()
	}
	vecs, err := ix.Embedder.Embed(embedCtx, embed.Document, texts)
	if err != nil {
		return 0, err
	}
	if len(vecs) != len(texts) {
		return 0, fmt.Errorf("embedder returned %d vectors for %d texts", len(vecs), len(texts))
	}
	err = st.InTx(ctx, func(tx store.Store) error {
		for i, c := range chunks {
			if err := tx.SetEmbedding(ctx, c.ID, model, vecs[i]); err != nil {
				return fmt.Errorf("store embedding: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(chunks), nil
}
