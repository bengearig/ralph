package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/taskmanager"
)

// projectCards matches the card records of the resources of project $1.
const projectCards = `(kind = 'initiative' AND entity_id IN (SELECT id FROM initiatives WHERE project_id = $1))
	OR (kind = 'milestone' AND entity_id IN (SELECT m.id FROM milestones m
		JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = $1))
	OR (kind = 'task' AND entity_id IN (SELECT t.id FROM tasks t
		JOIN milestones m ON m.id = t.milestone_id JOIN initiatives i ON i.id = m.initiative_id WHERE i.project_id = $1))`

// orphanCards matches the card records whose resource is in no project.
const orphanCards = `(kind = 'initiative' AND entity_id NOT IN (SELECT id FROM initiatives))
	OR (kind = 'milestone' AND entity_id NOT IN (SELECT id FROM milestones))
	OR (kind = 'task' AND entity_id NOT IN (SELECT id FROM tasks))`

const cardColumns = `kind, entity_id, provider, card_key, url, parent_key, content_hash, last_error, attempted_at, synced_at`

const cardByID = ` WHERE kind = $1 AND entity_id = $2 AND provider = $3`

func scanCard(row pgx.Row) (taskmanager.Record, error) {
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
	if !holdable(string(kind), provider) {
		return taskmanager.Record{}, mapError(pgx.ErrNoRows, what, false)
	}
	r, err := scanCard(s.q.QueryRow(ctx, `SELECT `+cardColumns+` FROM cards`+cardByID, string(kind), entityID, provider))
	if err != nil {
		return taskmanager.Record{}, mapError(err, what, false)
	}
	return r, nil
}

// SaveCard inserts the record or overwrites every field of the existing one.
func (s *Store) SaveCard(ctx context.Context, r taskmanager.Record) error {
	const what = "saving card record"
	if err := checkText(what, string(r.Kind), r.Provider, r.Key, r.URL, r.ParentKey, r.ContentHash, r.LastError); err != nil {
		return err
	}
	return s.write(ctx, func(tx *Store) error {
		_, err := tx.q.Exec(ctx,
			`INSERT INTO cards (`+cardColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			 ON CONFLICT (kind, entity_id, provider) DO UPDATE SET
			   card_key = excluded.card_key, url = excluded.url, parent_key = excluded.parent_key, content_hash = excluded.content_hash,
			   last_error = excluded.last_error, attempted_at = excluded.attempted_at, synced_at = excluded.synced_at`,
			string(r.Kind), r.EntityID, r.Provider, r.Key, r.URL, r.ParentKey, r.ContentHash, r.LastError,
			formatOptionalTime(r.AttemptedAt), formatOptionalTime(r.SyncedAt))
		return mapError(err, what, false)
	})
}

// ListCards returns the provider's records of the kind ordered by entity ID.
func (s *Store) ListCards(ctx context.Context, provider string, kind domain.Kind) ([]taskmanager.Record, error) {
	if !holdable(provider, string(kind)) {
		return []taskmanager.Record{}, nil
	}
	return queryAll(ctx, s.q, "listing card records", scanCard,
		`SELECT `+cardColumns+` FROM cards WHERE provider = $1 AND kind = $2 ORDER BY entity_id`, provider, string(kind))
}

// ListProjectCards returns the project's records of every provider.
func (s *Store) ListProjectCards(ctx context.Context, projectID int64) ([]taskmanager.Record, error) {
	const what = "listing project card records"
	if projectID == 0 {
		return nil, fmt.Errorf("%s: project ID is required: %w", what, domain.ErrInvalid)
	}
	return queryAll(ctx, s.q, what, scanCard,
		`SELECT `+cardColumns+` FROM cards WHERE `+projectCards+` ORDER BY kind, entity_id, provider`, projectID)
}

// DeleteCard removes the record; a missing record is not an error.
func (s *Store) DeleteCard(ctx context.Context, kind domain.Kind, entityID int64, provider string) error {
	if !holdable(string(kind), provider) {
		return nil
	}
	return s.write(ctx, func(tx *Store) error {
		_, err := tx.q.Exec(ctx, `DELETE FROM cards`+cardByID, string(kind), entityID, provider)
		return mapError(err, "deleting card record", false)
	})
}

// ClaimCard reserves the entity's card for creation. It takes no write lock: it
// inserts the record, or takes over a stale one by compare-and-swap on what it
// read, so staleness can be decided in Go as stored times do not sort.
func (s *Store) ClaimCard(ctx context.Context, kind domain.Kind, entityID int64, provider string, now time.Time, stale time.Duration) (bool, error) {
	const what = "claiming card"
	if err := checkText(what, string(kind), provider); err != nil {
		return false, err
	}
	for {
		tag, err := s.q.Exec(ctx,
			`INSERT INTO cards (kind, entity_id, provider, attempted_at) VALUES ($1, $2, $3, $4)
			 ON CONFLICT (kind, entity_id, provider) DO NOTHING`,
			string(kind), entityID, provider, formatTime(now))
		if err != nil {
			return false, mapError(err, what, false)
		}
		if tag.RowsAffected() > 0 {
			return true, nil
		}
		var key, lastError, attempted string
		err = s.q.QueryRow(ctx, `SELECT card_key, last_error, attempted_at FROM cards`+cardByID,
			string(kind), entityID, provider).Scan(&key, &lastError, &attempted)
		if errors.Is(err, pgx.ErrNoRows) {
			// Deleted since the insert met it.
			continue
		}
		if err != nil {
			return false, mapError(err, what, false)
		}
		at, err := parseOptionalTime(attempted)
		if err != nil {
			return false, fmt.Errorf("%s: %w", what, err)
		}
		if key != "" || (lastError == "" && at.After(now.Add(-stale))) {
			return false, nil
		}
		tag, err = s.q.Exec(ctx,
			`UPDATE cards SET attempted_at = $4, last_error = ''`+cardByID+
				` AND card_key = '' AND attempted_at = $5 AND last_error = $6`,
			string(kind), entityID, provider, formatTime(now), attempted, lastError)
		if err != nil {
			return false, mapError(err, what, false)
		}
		return tag.RowsAffected() > 0, nil
	}
}
