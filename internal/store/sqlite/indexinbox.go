package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

// EnqueueIndex queues the owner in the project's index inbox.
func (s *Store) EnqueueIndex(ctx context.Context, projectID int64, owner store.Owner, at time.Time) error {
	what := fmt.Sprintf("queueing %s %d for indexing", owner.Kind, owner.ID)
	if err := validChunkOwner(owner, what); err != nil {
		return err
	}
	when := formatTime(at)
	return s.inTx(ctx, func(tx *Store) error {
		queued, next, attempts, lastError := when, when, 0, ""
		// A claimed row gets a new ID, so its holder cannot complete the newer work.
		err := tx.q.QueryRowContext(ctx,
			`DELETE FROM index_inbox WHERE owner_kind = ? AND owner_id = ? AND claimed_until != ''
			 RETURNING queued_at, attempts, last_error, next_attempt_at`,
			string(owner.Kind), owner.ID).Scan(&queued, &attempts, &lastError, &next)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return mapError(err, what, false)
		}
		_, err = tx.q.ExecContext(ctx,
			`INSERT INTO index_inbox (project_id, owner_kind, owner_id, queued_at, attempts, last_error, next_attempt_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (owner_kind, owner_id) DO NOTHING`,
			projectID, string(owner.Kind), owner.ID, queued, attempts, lastError, next)
		return mapError(err, what, false)
	})
}

// ClaimIndexItems claims the due inbox rows of the project. Stored times are
// text of varying width, so due rows are picked in Go rather than by comparing
// the text in SQL.
func (s *Store) ClaimIndexItems(ctx context.Context, o store.ClaimIndexOptions) ([]store.IndexItem, error) {
	const what = "claiming index items"
	if o.Limit < 0 {
		return nil, fmt.Errorf("%s: negative limit %d: %w", what, o.Limit, domain.ErrInvalid)
	}
	out := []store.IndexItem{}
	err := s.inTx(ctx, func(tx *Store) error {
		out = out[:0]
		rows, err := tx.q.QueryContext(ctx,
			`SELECT id, project_id, owner_kind, owner_id, queued_at, attempts, last_error, next_attempt_at, claimed_until
			 FROM index_inbox WHERE project_id = ? AND id > ? ORDER BY id`, o.ProjectID, o.AfterID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() && (o.Limit == 0 || len(out) < o.Limit) {
			var it store.IndexItem
			var kind, queued, next, claimed string
			if err := rows.Scan(&it.ID, &it.ProjectID, &kind, &it.Owner.ID, &queued, &it.Attempts, &it.LastError, &next, &claimed); err != nil {
				return err
			}
			it.Owner.Kind = domain.Kind(kind)
			if it.QueuedAt, err = parseTime(queued); err != nil {
				return err
			}
			if it.NextAttemptAt, err = parseTime(next); err != nil {
				return err
			}
			if it.ClaimedUntil, err = parseOptionalTime(claimed); err != nil {
				return err
			}
			if it.ClaimedUntil.After(o.Now) || (!o.IgnoreWait && it.NextAttemptAt.After(o.Now)) {
				continue
			}
			out = append(out, it)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		until := o.Now.Add(o.Lease).UTC()
		for i := range out {
			if _, err := tx.q.ExecContext(ctx, `UPDATE index_inbox SET claimed_until = ?, attempts = attempts + 1 WHERE id = ?`,
				formatTime(until), out[i].ID); err != nil {
				return err
			}
			out[i].ClaimedUntil, out[i].Attempts = until, out[i].Attempts+1
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return slices.Clone(out), nil
}

// CompleteIndexItem deletes the inbox row.
func (s *Store) CompleteIndexItem(ctx context.Context, id int64) error {
	what := fmt.Sprintf("completing index item %d", id)
	res, err := s.q.ExecContext(ctx, `DELETE FROM index_inbox WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return affectedOne(res, what)
}

// FailIndexItem records a failed attempt and schedules the next one.
func (s *Store) FailIndexItem(ctx context.Context, id int64, message string, next time.Time) error {
	what := fmt.Sprintf("failing index item %d", id)
	res, err := s.q.ExecContext(ctx,
		`UPDATE index_inbox SET last_error = ?, next_attempt_at = ?, claimed_until = '' WHERE id = ?`,
		message, formatTime(next), id)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return affectedOne(res, what)
}

// ReleaseIndexItem undoes the claim of an inbox row.
func (s *Store) ReleaseIndexItem(ctx context.Context, id int64) error {
	what := fmt.Sprintf("releasing index item %d", id)
	res, err := s.q.ExecContext(ctx,
		`UPDATE index_inbox SET claimed_until = '', attempts = MAX(attempts - 1, 0) WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return affectedOne(res, what)
}

// CompleteIndexOwner deletes the owner's inbox row, if it has one.
func (s *Store) CompleteIndexOwner(ctx context.Context, owner store.Owner) error {
	_, err := s.q.ExecContext(ctx, `DELETE FROM index_inbox WHERE owner_kind = ? AND owner_id = ?`, string(owner.Kind), owner.ID)
	if err != nil {
		return fmt.Errorf("completing index of %s %d: %w", owner.Kind, owner.ID, err)
	}
	return nil
}

// FailIndexOwner records a failed attempt on the owner's inbox row, if it has one.
func (s *Store) FailIndexOwner(ctx context.Context, owner store.Owner, message string, next time.Time) error {
	_, err := s.q.ExecContext(ctx,
		`UPDATE index_inbox SET last_error = ?, next_attempt_at = ?, claimed_until = '' WHERE owner_kind = ? AND owner_id = ?`,
		message, formatTime(next), string(owner.Kind), owner.ID)
	if err != nil {
		return fmt.Errorf("failing index of %s %d: %w", owner.Kind, owner.ID, err)
	}
	return nil
}

// CountIndexQueue counts the project's inbox rows.
func (s *Store) CountIndexQueue(ctx context.Context, projectID int64) (int, error) {
	var n int
	if err := s.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM index_inbox WHERE project_id = ?`, projectID).Scan(&n); err != nil {
		return 0, fmt.Errorf("counting the index queue: %w", err)
	}
	return n, nil
}

// ListIndexItems returns the project's inbox rows, newest first.
func (s *Store) ListIndexItems(ctx context.Context, projectID int64, onlyFailed bool, limit int) ([]store.IndexItem, error) {
	const what = "listing index items"
	if limit < 0 {
		return nil, fmt.Errorf("%s: negative limit %d: %w", what, limit, domain.ErrInvalid)
	}
	query := `SELECT id, project_id, owner_kind, owner_id, queued_at, attempts, last_error, next_attempt_at, claimed_until
		FROM index_inbox WHERE project_id = ?`
	if onlyFailed {
		query += ` AND attempts > 0 AND last_error != ''`
	}
	query += ` ORDER BY id DESC`
	args := []any{projectID}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []store.IndexItem{}
	for rows.Next() {
		var it store.IndexItem
		var kind, queued, next, claimed string
		if err := rows.Scan(&it.ID, &it.ProjectID, &kind, &it.Owner.ID, &queued, &it.Attempts, &it.LastError, &next, &claimed); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		it.Owner.Kind = domain.Kind(kind)
		if it.QueuedAt, err = parseTime(queued); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if it.NextAttemptAt, err = parseTime(next); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if it.ClaimedUntil, err = parseOptionalTime(claimed); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}
