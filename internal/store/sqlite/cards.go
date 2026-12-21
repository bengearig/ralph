package sqlite

import (
	"context"
	"fmt"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
)

const cardColumns = `kind, entity_id, provider, card_key, url, parent_key, content_hash, last_error, attempted_at, synced_at`

func scanCard(row scanner) (taskmanager.Record, error) {
	var r taskmanager.Record
	var kind, attempted, synced string
	if err := row.Scan(&kind, &r.EntityID, &r.Provider, &r.Key, &r.URL, &r.ParentKey, &r.ContentHash, &r.LastError, &attempted, &synced); err != nil {
		return taskmanager.Record{}, err
	}
	r.Kind = domain.Kind(kind)
	var err error
	if r.AttemptedAt, err = parseOptionalTime(attempted); err != nil {
		return taskmanager.Record{}, err
	}
	if r.SyncedAt, err = parseOptionalTime(synced); err != nil {
		return taskmanager.Record{}, err
	}
	return r, nil
}

// GetCard returns the record of the entity's card at the provider.
func (s *Store) GetCard(ctx context.Context, kind domain.Kind, entityID int64, provider string) (taskmanager.Record, error) {
	const what = "getting card record"
	r, err := scanCard(s.q.QueryRowContext(ctx,
		`SELECT `+cardColumns+` FROM cards WHERE kind = ? AND entity_id = ? AND provider = ?`, string(kind), entityID, provider))
	if err != nil {
		return taskmanager.Record{}, mapError(err, what, false)
	}
	return r, nil
}

// SaveCard inserts the record or overwrites every field of the existing one.
func (s *Store) SaveCard(ctx context.Context, r taskmanager.Record) error {
	_, err := s.q.ExecContext(ctx,
		`INSERT INTO cards (`+cardColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (kind, entity_id, provider) DO UPDATE SET
		   card_key = excluded.card_key, url = excluded.url, parent_key = excluded.parent_key, content_hash = excluded.content_hash,
		   last_error = excluded.last_error, attempted_at = excluded.attempted_at, synced_at = excluded.synced_at`,
		string(r.Kind), r.EntityID, r.Provider, r.Key, r.URL, r.ParentKey, r.ContentHash, r.LastError,
		formatOptionalTime(r.AttemptedAt), formatOptionalTime(r.SyncedAt))
	return mapError(err, "saving card record", false)
}

// ListCards returns the provider's records of the kind ordered by entity ID.
func (s *Store) ListCards(ctx context.Context, provider string, kind domain.Kind) ([]taskmanager.Record, error) {
	const what = "listing card records"
	rows, err := s.q.QueryContext(ctx,
		`SELECT `+cardColumns+` FROM cards WHERE provider = ? AND kind = ? ORDER BY entity_id`, provider, string(kind))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []taskmanager.Record{}
	for rows.Next() {
		r, err := scanCard(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// ListProjectCards returns the project's records of every provider.
func (s *Store) ListProjectCards(ctx context.Context, projectID int64) ([]taskmanager.Record, error) {
	const what = "listing project card records"
	if projectID == 0 {
		return nil, fmt.Errorf("%s: project ID is required: %w", what, domain.ErrInvalid)
	}
	rows, err := s.q.QueryContext(ctx,
		`SELECT `+cardColumns+` FROM cards WHERE
		   (kind = 'initiative' AND entity_id IN (SELECT id FROM initiatives WHERE project_id = ?))
		OR (kind = 'milestone' AND entity_id IN (
		     SELECT m.id FROM milestones m JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = ?))
		OR (kind = 'task' AND entity_id IN (
		     SELECT t.id FROM tasks t JOIN milestones m ON m.id = t.milestone_id
		     JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = ?))
		ORDER BY kind, entity_id, provider`, projectID, projectID, projectID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []taskmanager.Record{}
	for rows.Next() {
		r, err := scanCard(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// DeleteCard removes the record; a missing record is not an error.
func (s *Store) DeleteCard(ctx context.Context, kind domain.Kind, entityID int64, provider string) error {
	_, err := s.q.ExecContext(ctx,
		`DELETE FROM cards WHERE kind = ? AND entity_id = ? AND provider = ?`, string(kind), entityID, provider)
	if err != nil {
		return fmt.Errorf("deleting card record: %w", err)
	}
	return nil
}

// ClaimCard reserves the entity's card for creation. Stored times are text of
// varying width, so staleness is decided in Go rather than in SQL.
func (s *Store) ClaimCard(ctx context.Context, kind domain.Kind, entityID int64, provider string, now time.Time, stale time.Duration) (bool, error) {
	const what = "claiming card"
	claimed := false
	err := s.inTx(ctx, func(tx *Store) error {
		claimed = false
		res, err := tx.q.ExecContext(ctx,
			`INSERT INTO cards (kind, entity_id, provider, attempted_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT (kind, entity_id, provider) DO NOTHING`,
			string(kind), entityID, provider, formatTime(now))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			claimed = true
			return nil
		}
		r, err := tx.GetCard(ctx, kind, entityID, provider)
		if err != nil {
			return err
		}
		if r.Key != "" || r.AttemptedAt.After(now.Add(-stale)) {
			return nil
		}
		if _, err := tx.q.ExecContext(ctx,
			`UPDATE cards SET attempted_at = ? WHERE kind = ? AND entity_id = ? AND provider = ?`,
			formatTime(now), string(kind), entityID, provider); err != nil {
			return err
		}
		claimed = true
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return claimed, nil
}
