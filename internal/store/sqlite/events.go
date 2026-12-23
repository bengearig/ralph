package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
)

const eventColumns = `e.id, e.project_id, e.type, e.version, e.kind, e.resource_id, e.payload, e.created_at,
	e.actor_id, (SELECT name FROM principals WHERE id = e.actor_id)`

const deliveryColumns = `d.id, d.event_id, d.consumer, d.attempts, d.last_error, d.next_attempt_at, d.claimed_until, d.delivered_at`

func scanEvent(row scanner, dest ...any) (event.Event, error) {
	var e event.Event
	var typ, kind, payload, created string
	var actorID sql.NullInt64
	var actor sql.NullString
	args := append([]any{&e.ID, &e.ProjectID, &typ, &e.Version, &kind, &e.ResourceID, &payload, &created, &actorID, &actor}, dest...)
	if err := row.Scan(args...); err != nil {
		return event.Event{}, err
	}
	e.Type, e.Kind, e.Payload = event.Type(typ), domain.Kind(kind), json.RawMessage(payload)
	e.ActorID, e.Actor = actorID.Int64, actor.String
	var err error
	if e.CreatedAt, err = parseTime(created); err != nil {
		return event.Event{}, err
	}
	return e, nil
}

func parseOptionalTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return parseTime(s)
}

// AppendEvent stores the event in the project's outbox.
func (s *Store) AppendEvent(ctx context.Context, e *event.Event) error {
	if !e.Type.Valid() {
		return fmt.Errorf("appending event: unknown type %q: %w", e.Type, domain.ErrInvalid)
	}
	if !json.Valid(e.Payload) {
		return fmt.Errorf("appending %s event: payload is not valid JSON: %w", e.Type, domain.ErrInvalid)
	}
	created := e.CreatedAt
	if created.IsZero() {
		created = s.now()
	}
	created = created.UTC()
	res, err := s.q.ExecContext(ctx,
		`INSERT INTO events (project_id, type, version, kind, resource_id, payload, actor_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ProjectID, string(e.Type), e.Version, string(e.Kind), e.ResourceID, string(e.Payload),
		sql.NullInt64{Int64: e.ActorID, Valid: e.ActorID != 0}, formatTime(created))
	if err != nil {
		return mapError(err, fmt.Sprintf("appending %s event", e.Type), false)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return fmt.Errorf("appending %s event: %w", e.Type, err)
	}
	e.ID, e.CreatedAt = id, created
	return nil
}

// GetEvent returns one of the project's events.
func (s *Store) GetEvent(ctx context.Context, projectID, id int64) (event.Event, error) {
	e, err := scanEvent(s.q.QueryRowContext(ctx,
		`SELECT `+eventColumns+` FROM events e WHERE e.project_id = ? AND e.id = ?`, projectID, id))
	if err != nil {
		return event.Event{}, mapError(err, fmt.Sprintf("getting event %d", id), false)
	}
	return e, nil
}

// ListEvents returns the project's events that pass the filter, oldest first.
func (s *Store) ListEvents(ctx context.Context, projectID int64, f event.Filter) ([]event.Event, error) {
	const what = "listing events"
	if f.Limit < 0 {
		return nil, fmt.Errorf("%s: negative limit %d: %w", what, f.Limit, domain.ErrInvalid)
	}
	query := `SELECT ` + eventColumns + ` FROM events e WHERE e.project_id = ? AND e.id > ?`
	args := []any{projectID, f.AfterID}
	if len(f.Types) > 0 {
		query += ` AND e.type IN (` + strings.TrimSuffix(strings.Repeat("?, ", len(f.Types)), ", ") + `)`
		for _, t := range f.Types {
			args = append(args, string(t))
		}
	}
	if f.Kind != "" {
		query += ` AND e.kind = ?`
		args = append(args, string(f.Kind))
	}
	if f.ResourceID != 0 {
		query += ` AND e.resource_id = ?`
		args = append(args, f.ResourceID)
	}
	query += ` ORDER BY e.id`
	if f.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	rows, err := s.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []event.Event{}
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// MaxEventID returns the project's highest event ID, or 0 when it has none.
func (s *Store) MaxEventID(ctx context.Context, projectID int64) (int64, error) {
	var id int64
	if err := s.q.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM events WHERE project_id = ?`, projectID).Scan(&id); err != nil {
		return 0, fmt.Errorf("reading the highest event ID: %w", err)
	}
	return id, nil
}

// ConsumerMark returns the consumer's last processed event ID.
func (s *Store) ConsumerMark(ctx context.Context, projectID int64, name string) (int64, bool, error) {
	var id int64
	err := s.q.QueryRowContext(ctx, `SELECT last_event_id FROM event_consumers WHERE project_id = ? AND name = ?`, projectID, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("reading consumer mark %q: %w", name, err)
	}
	return id, true, nil
}

// SetConsumerMark records the consumer's last processed event ID.
func (s *Store) SetConsumerMark(ctx context.Context, projectID int64, name string, id int64) error {
	_, err := s.q.ExecContext(ctx,
		`INSERT INTO event_consumers (project_id, name, last_event_id) VALUES (?, ?, ?)
		 ON CONFLICT (project_id, name) DO UPDATE SET last_event_id = excluded.last_event_id`,
		projectID, name, id)
	return mapError(err, fmt.Sprintf("setting consumer mark %q", name), false)
}

// CreateDeliveries stores the deliveries, skipping pairs that exist.
func (s *Store) CreateDeliveries(ctx context.Context, ds []event.Delivery) error {
	return s.inTx(ctx, func(tx *Store) error {
		for _, d := range ds {
			what := fmt.Sprintf("creating delivery of event %d to %q", d.EventID, d.Consumer)
			if d.Consumer == "" {
				return fmt.Errorf("%s: empty consumer: %w", what, domain.ErrInvalid)
			}
			var created string
			if err := tx.q.QueryRowContext(ctx, `SELECT created_at FROM events WHERE id = ?`, d.EventID).Scan(&created); err != nil {
				return mapError(err, what+": event", false)
			}
			next := created
			if !d.NextAttemptAt.IsZero() {
				next = formatTime(d.NextAttemptAt)
			}
			if _, err := tx.q.ExecContext(ctx,
				`INSERT INTO event_deliveries (event_id, consumer, next_attempt_at) VALUES (?, ?, ?)
				 ON CONFLICT (event_id, consumer) DO NOTHING`, d.EventID, d.Consumer, next); err != nil {
				return mapError(err, what, false)
			}
		}
		return nil
	})
}

// ClaimDeliveries claims the due deliveries of the named consumers. Stored
// times are text of varying width, so due rows are picked in Go rather than
// by comparing the text in SQL.
func (s *Store) ClaimDeliveries(ctx context.Context, o event.ClaimOptions) ([]event.Delivery, error) {
	const what = "claiming deliveries"
	if o.Limit < 0 {
		return nil, fmt.Errorf("%s: negative limit %d: %w", what, o.Limit, domain.ErrInvalid)
	}
	out := []event.Delivery{}
	if len(o.Consumers) == 0 {
		return out, nil
	}
	err := s.inTx(ctx, func(tx *Store) error {
		out = out[:0]
		marks := strings.TrimSuffix(strings.Repeat("?, ", len(o.Consumers)), ", ")
		args := []any{o.ProjectID}
		for _, c := range o.Consumers {
			args = append(args, c)
		}
		args = append(args, o.AfterEventID, o.AfterID)
		rows, err := tx.q.QueryContext(ctx,
			`SELECT `+eventColumns+`, `+deliveryColumns+`
			 FROM event_deliveries d JOIN events e ON e.id = d.event_id
			 WHERE e.project_id = ? AND d.delivered_at = '' AND d.consumer IN (`+marks+`)
			 AND (e.id, d.id) > (?, ?)
			 ORDER BY e.id, d.id`, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() && (o.Limit == 0 || len(out) < o.Limit) {
			var d event.Delivery
			var next, claimed, delivered string
			e, err := scanEvent(rows, &d.ID, &d.EventID, &d.Consumer, &d.Attempts, &d.LastError, &next, &claimed, &delivered)
			if err != nil {
				return err
			}
			d.Event = e
			if d.NextAttemptAt, err = parseTime(next); err != nil {
				return err
			}
			if d.ClaimedUntil, err = parseOptionalTime(claimed); err != nil {
				return err
			}
			if d.ClaimedUntil.After(o.Now) || (!o.IgnoreWait && d.NextAttemptAt.After(o.Now)) {
				continue
			}
			out = append(out, d)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		until := o.Now.Add(o.Lease).UTC()
		for i := range out {
			if _, err := tx.q.ExecContext(ctx, `UPDATE event_deliveries SET claimed_until = ?, attempts = attempts + 1 WHERE id = ?`,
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

// CompleteDelivery marks the delivery delivered.
func (s *Store) CompleteDelivery(ctx context.Context, id int64, at time.Time) error {
	what := fmt.Sprintf("completing delivery %d", id)
	res, err := s.q.ExecContext(ctx, `UPDATE event_deliveries SET delivered_at = ?, claimed_until = '' WHERE id = ?`, formatTime(at), id)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return affectedOne(res, what)
}

// FailDelivery records a failed attempt and schedules the next one.
func (s *Store) FailDelivery(ctx context.Context, id int64, message string, next time.Time) error {
	what := fmt.Sprintf("failing delivery %d", id)
	res, err := s.q.ExecContext(ctx,
		`UPDATE event_deliveries SET last_error = ?, next_attempt_at = ?, claimed_until = '' WHERE id = ?`,
		message, formatTime(next), id)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return affectedOne(res, what)
}

// ReleaseDelivery undoes the claim of an undelivered delivery.
func (s *Store) ReleaseDelivery(ctx context.Context, id int64) error {
	what := fmt.Sprintf("releasing delivery %d", id)
	res, err := s.q.ExecContext(ctx,
		`UPDATE event_deliveries SET claimed_until = '', attempts = MAX(attempts - 1, 0)
		 WHERE id = ? AND delivered_at = ''`, id)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return affectedOne(res, what)
}

// UpdateDeliveryDue sets the next attempt of the consumer's undelivered
// delivery of one of the project's events.
func (s *Store) UpdateDeliveryDue(ctx context.Context, projectID, eventID int64, consumer string, at time.Time) error {
	what := fmt.Sprintf("making the delivery of event %d to %q due", eventID, consumer)
	res, err := s.q.ExecContext(ctx,
		`UPDATE event_deliveries SET next_attempt_at = ?
		 WHERE event_id = ? AND consumer = ? AND delivered_at = ''
		 AND event_id IN (SELECT id FROM events WHERE project_id = ?)`,
		formatTime(at), eventID, consumer, projectID)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return affectedOne(res, what)
}

// ListDeliveries returns the project's undelivered deliveries, newest event first.
func (s *Store) ListDeliveries(ctx context.Context, projectID int64, f event.DeliveryFilter) ([]event.Delivery, error) {
	const what = "listing deliveries"
	if f.Limit < 0 {
		return nil, fmt.Errorf("%s: negative limit %d: %w", what, f.Limit, domain.ErrInvalid)
	}
	query := `SELECT ` + eventColumns + `, ` + deliveryColumns + `
		FROM event_deliveries d JOIN events e ON e.id = d.event_id
		WHERE e.project_id = ? AND d.delivered_at = ''`
	if f.OnlyFailed {
		query += ` AND d.attempts > 0 AND d.last_error != ''`
	}
	query += ` ORDER BY e.id DESC, d.id DESC`
	args := []any{projectID}
	if f.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	rows, err := s.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = rows.Close() }()
	out := []event.Delivery{}
	for rows.Next() {
		var d event.Delivery
		var next, claimed, delivered string
		e, err := scanEvent(rows, &d.ID, &d.EventID, &d.Consumer, &d.Attempts, &d.LastError, &next, &claimed, &delivered)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		d.Event = e
		if d.NextAttemptAt, err = parseTime(next); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if d.ClaimedUntil, err = parseOptionalTime(claimed); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// CountDeliveries counts the project's undelivered and failed deliveries.
func (s *Store) CountDeliveries(ctx context.Context, projectID int64) (event.DeliveryCounts, error) {
	var c event.DeliveryCounts
	err := s.q.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(CASE WHEN d.attempts > 0 AND d.last_error != '' THEN 1 ELSE 0 END), 0)
		 FROM event_deliveries d JOIN events e ON e.id = d.event_id
		 WHERE e.project_id = ? AND d.delivered_at = ''`, projectID).Scan(&c.Queued, &c.Failed)
	if err != nil {
		return event.DeliveryCounts{}, fmt.Errorf("counting deliveries: %w", err)
	}
	return c, nil
}
