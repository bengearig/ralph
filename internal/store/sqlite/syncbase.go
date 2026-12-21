package sqlite

import (
	"context"
	"fmt"

	"github.com/bengearig/ralph/internal/store"
)

// ListSyncBase returns the project's sync base rows ordered by kind then key.
func (s *Store) ListSyncBase(ctx context.Context, projectID int64) ([]store.SyncBaseRow, error) {
	const what = "listing plan sync base"
	rows, err := s.q.QueryContext(ctx,
		`SELECT kind, stable_id, content, synced_at FROM plan_sync_base WHERE project_id = ? ORDER BY kind, stable_id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []store.SyncBaseRow{}
	for rows.Next() {
		var r store.SyncBaseRow
		var synced string
		if err := rows.Scan(&r.Kind, &r.Key, &r.Content, &synced); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if r.SyncedAt, err = parseTime(synced); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// SaveSyncBase upserts the rows in one transaction.
func (s *Store) SaveSyncBase(ctx context.Context, projectID int64, rows []store.SyncBaseRow) error {
	if len(rows) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *Store) error {
		for _, r := range rows {
			if _, err := tx.q.ExecContext(ctx,
				`INSERT INTO plan_sync_base (project_id, kind, stable_id, content, synced_at) VALUES (?, ?, ?, ?, ?)
				 ON CONFLICT (project_id, kind, stable_id) DO UPDATE SET
				   content = excluded.content, synced_at = excluded.synced_at`,
				projectID, r.Kind, r.Key, r.Content, formatTime(r.SyncedAt)); err != nil {
				return mapError(err, fmt.Sprintf("saving plan sync base %s %q", r.Kind, r.Key), false)
			}
		}
		return nil
	})
}

// DeleteSyncBase removes the named rows; a missing key is not an error.
func (s *Store) DeleteSyncBase(ctx context.Context, projectID int64, keys []store.SyncBaseKey) error {
	if len(keys) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *Store) error {
		for _, k := range keys {
			if _, err := tx.q.ExecContext(ctx,
				`DELETE FROM plan_sync_base WHERE project_id = ? AND kind = ? AND stable_id = ?`,
				projectID, k.Kind, k.Key); err != nil {
				return fmt.Errorf("deleting plan sync base %s %q: %w", k.Kind, k.Key, err)
			}
		}
		return nil
	})
}
