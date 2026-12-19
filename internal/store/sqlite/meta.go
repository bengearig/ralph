package sqlite

import (
	"context"
	"fmt"
)

// GetMeta returns the metadata value, or store.ErrNotFound.
func (s *Store) GetMeta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.q.QueryRowContext(ctx, `SELECT value FROM store_meta WHERE key = ?`, key).Scan(&v)
	return v, mapError(err, fmt.Sprintf("metadata %q", key), false)
}

// SetMetaIfAbsent keeps value only when key has none and returns the kept value.
func (s *Store) SetMetaIfAbsent(ctx context.Context, key, value string) (string, error) {
	what := fmt.Sprintf("keeping metadata %q", key)
	var kept string
	err := s.inTx(ctx, func(tx *Store) error {
		if _, err := tx.q.ExecContext(ctx,
			`INSERT INTO store_meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO NOTHING`, key, value); err != nil {
			return mapError(err, what, false)
		}
		var err error
		kept, err = tx.GetMeta(ctx, key)
		return err
	})
	return kept, err
}
