package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/store"
)

const indexItemColumns = `id, project_id, owner_kind, owner_id, queued_at, attempts, last_error, next_attempt_at, claimed_until`

func scanIndexItem(row pgx.Row) (store.IndexItem, error) {
	var it store.IndexItem
	var kind, queued, next, claimed string
	if err := row.Scan(&it.ID, &it.ProjectID, &kind, &it.Owner.ID, &queued, &it.Attempts, &it.LastError, &next, &claimed); err != nil {
		return store.IndexItem{}, err
	}
	it.Owner.Kind = domain.Kind(kind)
	var err error
	if it.QueuedAt, err = parseTime(queued); err != nil {
		return store.IndexItem{}, err
	}
	if it.NextAttemptAt, err = parseTime(next); err != nil {
		return store.IndexItem{}, err
	}
	if it.ClaimedUntil, err = parseOptionalTime(claimed); err != nil {
		return store.IndexItem{}, err
	}
	return it, nil
}

// queryIndexItems returns the rows the query yields, never nil.
func (s *Store) queryIndexItems(ctx context.Context, what, query string, args ...any) ([]store.IndexItem, error) {
	rows, err := s.q.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer rows.Close()
	out := []store.IndexItem{}
	for rows.Next() {
		it, err := scanIndexItem(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// EnqueueIndex queues the owner in the project's index inbox and holds its row
// until the transaction ends, so that no claim takes it before then.
func (s *Store) EnqueueIndex(ctx context.Context, projectID int64, owner store.Owner, at time.Time) error {
	if !slices.Contains(domain.Kinds(), owner.Kind) {
		return fmt.Errorf("queueing %d for indexing: owner kind %q cannot own chunks: %w", owner.ID, owner.Kind, domain.ErrInvalid)
	}
	what := fmt.Sprintf("queueing %s %d for indexing", owner.Kind, owner.ID)
	when := formatTime(at)
	return s.write(ctx, func(tx *Store) error {
		queued, next, attempts, lastError := when, when, 0, ""
		// Deleting locks the row, claimed or not; the new ID stops anyone who
		// claimed the old one from completing the newer work.
		err := tx.q.QueryRow(ctx,
			`DELETE FROM index_inbox WHERE owner_kind = $1 AND owner_id = $2
			 RETURNING queued_at, attempts, last_error, next_attempt_at`,
			string(owner.Kind), owner.ID).Scan(&queued, &attempts, &lastError, &next)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return mapError(err, what, false)
		}
		_, err = tx.q.Exec(ctx,
			`INSERT INTO index_inbox (project_id, owner_kind, owner_id, queued_at, attempts, last_error, next_attempt_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			projectID, string(owner.Kind), owner.ID, queued, attempts, lastError, next)
		return mapError(err, what, false)
	})
}

// ClaimIndexItems claims the due inbox rows of the project in one statement,
// passing over those another claim or an EnqueueIndex has locked.
func (s *Store) ClaimIndexItems(ctx context.Context, o store.ClaimIndexOptions) ([]store.IndexItem, error) {
	const what = "claiming index items"
	if o.Limit < 0 {
		return nil, fmt.Errorf("%s: negative limit %d: %w", what, o.Limit, domain.ErrInvalid)
	}
	until := o.Now.Add(o.Lease).UTC()
	return s.queryIndexItems(ctx, what,
		`WITH due AS MATERIALIZED (
			SELECT id FROM index_inbox
			WHERE project_id = $1 AND id > $2 AND ralph_time_key(claimed_until) <= $3
				AND ($4 OR ralph_time_key(next_attempt_at) <= $3)
			ORDER BY id LIMIT $5 FOR UPDATE SKIP LOCKED
		), claimed AS (
			UPDATE index_inbox x SET claimed_until = $6, attempts = x.attempts + 1
			FROM due WHERE x.id = due.id RETURNING x.*
		)
		SELECT `+indexItemColumns+` FROM claimed ORDER BY id`,
		o.ProjectID, o.AfterID, timeKey(o.Now), o.IgnoreWait, limitArg(o.Limit), formatTime(until))
}

// CompleteIndexItem deletes the inbox row. It takes no write lock.
func (s *Store) CompleteIndexItem(ctx context.Context, id int64) error {
	what := fmt.Sprintf("completing index item %d", id)
	tag, err := s.q.Exec(ctx, `DELETE FROM index_inbox WHERE id = $1`, id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(tag, what)
}

// FailIndexItem records a failed attempt and schedules the next one. It takes no
// write lock.
func (s *Store) FailIndexItem(ctx context.Context, id int64, message string, next time.Time) error {
	what := fmt.Sprintf("failing index item %d", id)
	if err := checkText(what, message); err != nil {
		return err
	}
	tag, err := s.q.Exec(ctx,
		`UPDATE index_inbox SET last_error = $1, next_attempt_at = $2, claimed_until = '' WHERE id = $3`,
		message, formatTime(next), id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(tag, what)
}

// ReleaseIndexItem undoes the claim of an inbox row.
func (s *Store) ReleaseIndexItem(ctx context.Context, id int64) error {
	return s.setColumns(ctx, fmt.Sprintf("releasing index item %d", id),
		`UPDATE index_inbox SET claimed_until = '', attempts = GREATEST(attempts - 1, 0) WHERE id = $1`, id)
}

// CompleteIndexOwner deletes the owner's inbox row, if it has one. It takes no
// write lock.
func (s *Store) CompleteIndexOwner(ctx context.Context, owner store.Owner) error {
	if !holdable(string(owner.Kind)) {
		return nil
	}
	_, err := s.q.Exec(ctx, `DELETE FROM index_inbox WHERE owner_kind = $1 AND owner_id = $2`, string(owner.Kind), owner.ID)
	return mapError(err, fmt.Sprintf("completing index of %s %d", owner.Kind, owner.ID), false)
}

// FailIndexOwner records a failed attempt on the owner's inbox row, if it has
// one. It takes no write lock.
func (s *Store) FailIndexOwner(ctx context.Context, owner store.Owner, message string, next time.Time) error {
	if !holdable(string(owner.Kind)) {
		return nil
	}
	what := fmt.Sprintf("failing index of %s %d", owner.Kind, owner.ID)
	if err := checkText(what, message); err != nil {
		return err
	}
	_, err := s.q.Exec(ctx,
		`UPDATE index_inbox SET last_error = $1, next_attempt_at = $2, claimed_until = ''
		 WHERE owner_kind = $3 AND owner_id = $4`,
		message, formatTime(next), string(owner.Kind), owner.ID)
	return mapError(err, what, false)
}

// ListIndexItems returns the project's inbox rows, newest first.
func (s *Store) ListIndexItems(ctx context.Context, projectID int64, onlyFailed bool, limit int) ([]store.IndexItem, error) {
	const what = "listing index items"
	if limit < 0 {
		return nil, fmt.Errorf("%s: negative limit %d: %w", what, limit, domain.ErrInvalid)
	}
	query := `SELECT ` + indexItemColumns + ` FROM index_inbox WHERE project_id = $1`
	if onlyFailed {
		query += ` AND attempts > 0 AND last_error != ''`
	}
	return s.queryIndexItems(ctx, what, query+` ORDER BY id DESC LIMIT $2`, projectID, limitArg(limit))
}

// CountIndexQueue counts the project's inbox rows.
func (s *Store) CountIndexQueue(ctx context.Context, projectID int64) (int, error) {
	var n int
	if err := s.q.QueryRow(ctx, `SELECT COUNT(*) FROM index_inbox WHERE project_id = $1`, projectID).Scan(&n); err != nil {
		return 0, fmt.Errorf("counting the index queue: %w", err)
	}
	return n, nil
}
