package search

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"slices"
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
	// ReindexCommand is what search messages say to run; empty means a local
	// index run.
	ReindexCommand string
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
// another model, and returns how many it embedded. It works in batches, each
// under its own Timeout and stored once embedded. On an error, earlier batches
// stay stored and are counted; an embedder error is returned unchanged.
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
	for _, c := range chunks {
		if c.Embedding == nil || c.Model != model {
			stale = append(stale, c)
		}
	}
	if len(stale) == 0 {
		return 0, nil
	}

	var embedded int
	for batch := range slices.Chunk(stale, defaultBackfillBatch) {
		n, err := ix.embedChunks(ctx, st, model, batch)
		if err != nil {
			return embedded, err
		}
		embedded += n
	}
	ix.logger().Debug("embedded chunks", "kind", owner.Kind, "id", owner.ID, "count", embedded, "model", model)
	return embedded, nil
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
