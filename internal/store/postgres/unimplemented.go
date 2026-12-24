package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/bengearig/ralph/internal/store"
)

func notImplemented(method string) error {
	return fmt.Errorf("the PostgreSQL store does not implement %s yet: %w", method, errors.ErrUnsupported)
}

func (*Store) ReplaceChunks(context.Context, store.Owner, []store.Chunk) error {
	return notImplemented("ReplaceChunks")
}

func (*Store) OwnerChunks(context.Context, store.Owner) ([]store.Chunk, error) {
	return nil, notImplemented("OwnerChunks")
}

func (*Store) SetEmbedding(context.Context, int64, string, []float32) error {
	return notImplemented("SetEmbedding")
}

func (*Store) StaleChunks(context.Context, int64, string, int) ([]store.Chunk, error) {
	return nil, notImplemented("StaleChunks")
}

func (*Store) CountStaleChunks(context.Context, int64, string) (int, error) {
	return 0, notImplemented("CountStaleChunks")
}

func (*Store) EmbeddedChunks(context.Context, string, store.ChunkFilter) ([]store.Chunk, error) {
	return nil, notImplemented("EmbeddedChunks")
}

func (*Store) KeywordSearch(context.Context, string, store.ChunkFilter, int) ([]store.KeywordHit, error) {
	return nil, notImplemented("KeywordSearch")
}
