package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
)

// AppendEvent stores the event in the project's outbox.
func (s *Store) AppendEvent(ctx context.Context, e *event.Event) error {
	if !e.Type.Valid() {
		return fmt.Errorf("appending event: unknown type %q: %w", e.Type, domain.ErrInvalid)
	}
	if !json.Valid(e.Payload) {
		return fmt.Errorf("appending %s event: payload is not valid JSON: %w", e.Type, domain.ErrInvalid)
	}
	what := fmt.Sprintf("appending %s event", e.Type)
	if err := checkText(what, string(e.Kind), string(e.Payload)); err != nil {
		return err
	}
	var actor *int64
	if e.ActorID != 0 {
		actor = &e.ActorID
	}
	var id int64
	var created time.Time
	err := s.write(ctx, func(tx *Store) error {
		created = createdOr(e.CreatedAt, time.Now())
		return mapError(tx.q.QueryRow(ctx,
			`INSERT INTO events (project_id, type, version, kind, resource_id, payload, actor_id, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
			e.ProjectID, string(e.Type), e.Version, string(e.Kind), e.ResourceID, string(e.Payload),
			actor, formatTime(created)).Scan(&id), what, false)
	})
	if err != nil {
		return err
	}
	e.ID, e.CreatedAt = id, created
	return nil
}

// MaxEventID returns the project's highest event ID, or 0 when it has none.
func (s *Store) MaxEventID(ctx context.Context, projectID int64) (int64, error) {
	var id int64
	if err := s.q.QueryRow(ctx, `SELECT COALESCE(MAX(id), 0) FROM events WHERE project_id = $1`, projectID).Scan(&id); err != nil {
		return 0, fmt.Errorf("reading the highest event ID: %w", err)
	}
	return id, nil
}
