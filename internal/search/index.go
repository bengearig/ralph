package search

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/bengearig/ralph/internal/embed"
	"github.com/bengearig/ralph/internal/store"
)

// Item is the text of one owner to index.
type Item struct {
	Owner        store.Owner
	InitiativeID int64
	Title, Body  string
}

// Index chunks owners and keeps their chunk embeddings current.
type Index struct {
	// Embedder is nil when embeddings are off.
	Embedder embed.Embedder
	Chunker  Chunker
	// Timeout bounds one embedding call when positive.
	Timeout time.Duration
	// Log is nil to discard.
	Log *slog.Logger
}

// Model returns the embedder's identity, or "" without an embedder.
func (ix *Index) Model() string {
	if ix.Embedder == nil {
		return ""
	}
	return ix.Embedder.Model()
}

// Chunk replaces the owner's chunks with the item's chunked text and returns
// their count. Pass a transaction store to make it part of a write.
func (ix *Index) Chunk(ctx context.Context, st store.Store, it Item) (int, error) {
	texts := ix.Chunker.Split(it.Title, it.Body)
	chunks := make([]store.Chunk, len(texts))
	for i, t := range texts {
		chunks[i] = store.Chunk{InitiativeID: it.InitiativeID, Seq: i, Text: t, ContentHash: hash(t)}
	}
	if err := st.ReplaceChunks(ctx, it.Owner, chunks); err != nil {
		return 0, fmt.Errorf("replace chunks: %w", err)
	}
	return len(chunks), nil
}

// EmbedOwner embeds the owner's chunks that lack an embedding or have one from
// another model, and returns how many it embedded. An embedder error is
// returned unchanged and nothing is stored.
func (ix *Index) EmbedOwner(ctx context.Context, st store.Store, owner store.Owner) (int, error) {
	if ix.Embedder == nil {
		return 0, nil
	}
	model := ix.Embedder.Model()
	chunks, err := st.OwnerChunks(ctx, owner)
	if err != nil {
		return 0, fmt.Errorf("load chunks: %w", err)
	}
	var stale []store.Chunk
	var texts []string
	for _, c := range chunks {
		if c.Embedding == nil || c.Model != model {
			stale = append(stale, c)
			texts = append(texts, c.Text)
		}
	}
	if len(stale) == 0 {
		return 0, nil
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
		for i, c := range stale {
			if err := tx.SetEmbedding(ctx, c.ID, model, vecs[i]); err != nil {
				return fmt.Errorf("store embedding: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	ix.logger().Debug("embedded chunks", "kind", owner.Kind, "id", owner.ID, "count", len(stale), "model", model)
	return len(stale), nil
}

func (ix *Index) logger() *slog.Logger {
	if ix.Log == nil {
		return slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return ix.Log
}

func hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
