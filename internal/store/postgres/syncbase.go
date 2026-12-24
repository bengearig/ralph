package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/store"
)

// ListSyncBase returns the project's sync base rows ordered by kind then key.
func (s *Store) ListSyncBase(ctx context.Context, projectID int64) ([]store.SyncBaseRow, error) {
	return queryAll(ctx, s.q, "listing plan sync base", func(row pgx.Row) (store.SyncBaseRow, error) {
		var r store.SyncBaseRow
		var synced string
		if err := row.Scan(&r.Kind, &r.Key, &r.Content, &synced); err != nil {
			return store.SyncBaseRow{}, err
		}
		var err error
		r.SyncedAt, err = parseTime(synced)
		return r, err
	}, `SELECT kind, stable_id, content, synced_at FROM plan_sync_base WHERE project_id = $1 ORDER BY kind, stable_id`,
		projectID)
}

// SaveSyncBase upserts the rows in one transaction.
func (s *Store) SaveSyncBase(ctx context.Context, projectID int64, rows []store.SyncBaseRow) error {
	if len(rows) == 0 {
		return nil
	}
	for n, r := range rows {
		if err := checkText(fmt.Sprintf("saving plan sync base of project %d: row %d", projectID, n), r.Kind, r.Key, r.Content); err != nil {
			return err
		}
	}
	return s.write(ctx, func(tx *Store) error {
		for _, r := range rows {
			if _, err := tx.q.Exec(ctx,
				`INSERT INTO plan_sync_base (project_id, kind, stable_id, content, synced_at) VALUES ($1, $2, $3, $4, $5)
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
	return s.write(ctx, func(tx *Store) error {
		for _, k := range keys {
			if !holdable(k.Kind, k.Key) {
				continue
			}
			if _, err := tx.q.Exec(ctx,
				`DELETE FROM plan_sync_base WHERE project_id = $1 AND kind = $2 AND stable_id = $3`,
				projectID, k.Kind, k.Key); err != nil {
				return mapError(err, fmt.Sprintf("deleting plan sync base %s %q", k.Kind, k.Key), false)
			}
		}
		return nil
	})
}
