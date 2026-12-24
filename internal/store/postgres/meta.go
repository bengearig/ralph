package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// GetMeta returns the metadata value, or store.ErrNotFound.
func (s *Store) GetMeta(ctx context.Context, key string) (string, error) {
	what := fmt.Sprintf("metadata %q", key)
	if !holdable(key) {
		return "", mapError(pgx.ErrNoRows, what, false)
	}
	var v string
	err := s.q.QueryRow(ctx, `SELECT value FROM store_meta WHERE key = $1`, key).Scan(&v)
	return v, mapError(err, what, false)
}

// SetMetaIfAbsent keeps value only when key has none and returns the kept value.
func (s *Store) SetMetaIfAbsent(ctx context.Context, key, value string) (string, error) {
	if err := checkText("keeping metadata", key, value); err != nil {
		return "", err
	}
	what := fmt.Sprintf("keeping metadata %q", key)
	var kept string
	err := s.write(ctx, func(tx *Store) error {
		if _, err := tx.q.Exec(ctx,
			`INSERT INTO store_meta (key, value) VALUES ($1, $2) ON CONFLICT (key) DO NOTHING`, key, value); err != nil {
			return mapError(err, what, false)
		}
		var err error
		kept, err = tx.GetMeta(ctx, key)
		return err
	})
	return kept, err
}
