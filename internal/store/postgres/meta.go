package postgres

import (
	"context"
	"fmt"
)

// GetMeta returns the metadata value, or store.ErrNotFound.
func (s *Store) GetMeta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.q.QueryRow(ctx, `SELECT value FROM store_meta WHERE key = $1`, key).Scan(&v)
	return v, mapError(err, fmt.Sprintf("metadata %q", key), false)
}

// SetMetaIfAbsent keeps value only when key has none and returns the kept value.
func (s *Store) SetMetaIfAbsent(ctx context.Context, key, value string) (string, error) {
	// A single insert that depends on no earlier read needs no write lock.
	if _, err := s.q.Exec(ctx,
		`INSERT INTO store_meta (key, value) VALUES ($1, $2) ON CONFLICT (key) DO NOTHING`, key, value); err != nil {
		return "", mapError(err, fmt.Sprintf("keeping metadata %q", key), false)
	}
	return s.GetMeta(ctx, key)
}
