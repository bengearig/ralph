package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

const eventColumns = `e.id, e.project_id, e.type, e.version, e.kind, e.resource_id, e.payload, e.created_at,
	e.actor_id, (SELECT name FROM principals WHERE id = e.actor_id)`

const deliveryColumns = `d.id, d.event_id, d.consumer, d.attempts, d.last_error, d.next_attempt_at, d.claimed_until, d.delivered_at`

func scanEvent(row pgx.Row, dest ...any) (event.Event, error) {
	var e event.Event
	var typ, kind, payload, created string
	var actorID *int64
	var actor *string
	args := append([]any{&e.ID, &e.ProjectID, &typ, &e.Version, &kind, &e.ResourceID, &payload, &created, &actorID, &actor}, dest...)
	if err := row.Scan(args...); err != nil {
		return event.Event{}, err
	}
	e.Type, e.Kind, e.Payload = event.Type(typ), domain.Kind(kind), json.RawMessage(payload)
	if actorID != nil {
		e.ActorID = *actorID
	}
	if actor != nil {
		e.Actor = *actor
	}
	var err error
	if e.CreatedAt, err = parseTime(created); err != nil {
		return event.Event{}, err
	}
	return e, nil
}

func scanDelivery(row pgx.Row) (event.Delivery, error) {
	var d event.Delivery
	var next, claimed, delivered string
	e, err := scanEvent(row, &d.ID, &d.EventID, &d.Consumer, &d.Attempts, &d.LastError, &next, &claimed, &delivered)
	if err != nil {
		return event.Delivery{}, err
	}
	d.Event = e
	if d.NextAttemptAt, err = parseTime(next); err != nil {
		return event.Delivery{}, err
	}
	if d.ClaimedUntil, err = parseOptionalTime(claimed); err != nil {
		return event.Delivery{}, err
	}
	if d.DeliveredAt, err = parseOptionalTime(delivered); err != nil {
		return event.Delivery{}, err
	}
	return d, nil
}

// queryDeliveries returns the deliveries the query yields, never nil.
func (s *Store) queryDeliveries(ctx context.Context, what, query string, args ...any) ([]event.Delivery, error) {
	rows, err := s.q.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer rows.Close()
	out := []event.Delivery{}
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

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

// GetEvent returns one of the project's events.
func (s *Store) GetEvent(ctx context.Context, projectID, id int64) (event.Event, error) {
	e, err := scanEvent(s.q.QueryRow(ctx,
		`SELECT `+eventColumns+` FROM events e WHERE e.project_id = $1 AND e.id = $2`, projectID, id))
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
	out := []event.Event{}
	if !holdable(string(f.Kind)) {
		return out, nil
	}
	var args queryArgs
	query := `SELECT ` + eventColumns + ` FROM events e WHERE e.project_id = ` + args.add(projectID) +
		` AND e.id > ` + args.add(f.AfterID)
	if len(f.Types) > 0 {
		// A type that is not text matches no event.
		types := make([]string, 0, len(f.Types))
		for _, t := range f.Types {
			if holdable(string(t)) {
				types = append(types, string(t))
			}
		}
		query += ` AND e.type = ANY(` + args.add(types) + `)`
	}
	if f.Kind != "" {
		query += ` AND e.kind = ` + args.add(string(f.Kind))
	}
	if f.ResourceID != 0 {
		query += ` AND e.resource_id = ` + args.add(f.ResourceID)
	}
	query += ` ORDER BY e.id`
	if f.Limit > 0 {
		query += ` LIMIT ` + args.add(f.Limit)
	}
	rows, err := s.q.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer rows.Close()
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

// ConsumerMark returns the consumer's last processed event ID.
func (s *Store) ConsumerMark(ctx context.Context, projectID int64, name string) (int64, bool, error) {
	if !holdable(name) {
		return 0, false, nil
	}
	var id int64
	err := s.q.QueryRow(ctx,
		`SELECT last_event_id FROM event_consumers WHERE project_id = $1 AND name = $2`, projectID, name).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("reading consumer mark %q: %w", name, err)
	}
	return id, true, nil
}

// SetConsumerMark records the consumer's last processed event ID.
func (s *Store) SetConsumerMark(ctx context.Context, projectID int64, name string, id int64) error {
	if err := checkText("setting a consumer mark", name); err != nil {
		return err
	}
	what := fmt.Sprintf("setting consumer mark %q", name)
	return s.write(ctx, func(tx *Store) error {
		_, err := tx.q.Exec(ctx,
			`INSERT INTO event_consumers (project_id, name, last_event_id) VALUES ($1, $2, $3)
			 ON CONFLICT (project_id, name) DO UPDATE SET last_event_id = excluded.last_event_id`,
			projectID, name, id)
		return mapError(err, what, false)
	})
}

// CreateDeliveries stores the deliveries, skipping pairs that exist.
func (s *Store) CreateDeliveries(ctx context.Context, ds []event.Delivery) error {
	return s.write(ctx, func(tx *Store) error {
		for _, d := range ds {
			if err := checkText(fmt.Sprintf("creating a delivery of event %d", d.EventID), d.Consumer); err != nil {
				return err
			}
			what := fmt.Sprintf("creating delivery of event %d to %q", d.EventID, d.Consumer)
			if d.Consumer == "" {
				return fmt.Errorf("%s: empty consumer: %w", what, domain.ErrInvalid)
			}
			var created string
			if err := tx.q.QueryRow(ctx, `SELECT created_at FROM events WHERE id = $1`, d.EventID).Scan(&created); err != nil {
				return mapError(err, what+": event", false)
			}
			next := created
			if !d.NextAttemptAt.IsZero() {
				next = formatTime(d.NextAttemptAt)
			}
			if _, err := tx.q.Exec(ctx,
				`INSERT INTO event_deliveries (event_id, consumer, next_attempt_at) VALUES ($1, $2, $3)
				 ON CONFLICT (event_id, consumer) DO NOTHING`, d.EventID, d.Consumer, next); err != nil {
				return mapError(err, what, false)
			}
		}
		return nil
	})
}

// ClaimDeliveries claims the due deliveries of the named consumers in one
// statement, passing over those another claim has locked.
func (s *Store) ClaimDeliveries(ctx context.Context, o event.ClaimOptions) ([]event.Delivery, error) {
	const what = "claiming deliveries"
	if o.Limit < 0 {
		return nil, fmt.Errorf("%s: negative limit %d: %w", what, o.Limit, domain.ErrInvalid)
	}
	consumers := slices.DeleteFunc(slices.Clone(o.Consumers), func(c string) bool { return !holdable(c) })
	if len(consumers) == 0 {
		return []event.Delivery{}, nil
	}
	until := o.Now.Add(o.Lease).UTC()
	return s.queryDeliveries(ctx, what,
		`WITH due AS MATERIALIZED (
			SELECT d.id FROM event_deliveries d JOIN events e ON e.id = d.event_id
			WHERE e.project_id = $1 AND d.delivered_at = '' AND d.consumer = ANY($2) AND (e.id, d.id) > ($3, $4)
				AND ralph_time_key(d.claimed_until) <= $5 AND ($6 OR ralph_time_key(d.next_attempt_at) <= $5)
			ORDER BY e.id, d.id LIMIT $7 FOR UPDATE OF d SKIP LOCKED
		), claimed AS (
			UPDATE event_deliveries x SET claimed_until = $8, attempts = x.attempts + 1
			FROM due WHERE x.id = due.id RETURNING x.*
		)
		SELECT `+eventColumns+`, `+deliveryColumns+`
		FROM claimed d JOIN events e ON e.id = d.event_id
		ORDER BY e.id, d.id`,
		o.ProjectID, consumers, o.AfterEventID, o.AfterID, timeKey(o.Now), o.IgnoreWait,
		limitArg(o.Limit), formatTime(until))
}

// CompleteDelivery marks the delivery delivered. It takes no write lock.
func (s *Store) CompleteDelivery(ctx context.Context, id int64, at time.Time) error {
	what := fmt.Sprintf("completing delivery %d", id)
	tag, err := s.q.Exec(ctx,
		`UPDATE event_deliveries SET delivered_at = $1, claimed_until = '' WHERE id = $2`, formatTime(at), id)
	if err != nil {
		return mapError(err, what, false)
	}
	return affectedOne(tag, what)
}

// FailDelivery records a failed attempt and schedules the next one.
func (s *Store) FailDelivery(ctx context.Context, id int64, message string, next time.Time) error {
	what := fmt.Sprintf("failing delivery %d", id)
	if err := checkText(what, message); err != nil {
		return err
	}
	return s.setColumns(ctx, what,
		`UPDATE event_deliveries SET last_error = $1, next_attempt_at = $2, claimed_until = '' WHERE id = $3`,
		message, formatTime(next), id)
}

// ReleaseDelivery undoes the claim of an undelivered delivery.
func (s *Store) ReleaseDelivery(ctx context.Context, id int64) error {
	return s.setColumns(ctx, fmt.Sprintf("releasing delivery %d", id),
		`UPDATE event_deliveries SET claimed_until = '', attempts = GREATEST(attempts - 1, 0)
		 WHERE id = $1 AND delivered_at = ''`, id)
}

// UpdateDeliveryDue sets the next attempt of the consumer's undelivered
// delivery of one of the project's events.
func (s *Store) UpdateDeliveryDue(ctx context.Context, projectID, eventID int64, consumer string, at time.Time) error {
	if !holdable(consumer) {
		return fmt.Errorf("making a delivery of event %d due: %w", eventID, store.ErrNotFound)
	}
	return s.setColumns(ctx, fmt.Sprintf("making the delivery of event %d to %q due", eventID, consumer),
		`UPDATE event_deliveries SET next_attempt_at = $1
		 WHERE event_id = $2 AND consumer = $3 AND delivered_at = ''
		 AND event_id IN (SELECT id FROM events WHERE project_id = $4)`,
		formatTime(at), eventID, consumer, projectID)
}

// ListDeliveries returns the project's undelivered deliveries, newest event first.
func (s *Store) ListDeliveries(ctx context.Context, projectID int64, f event.DeliveryFilter) ([]event.Delivery, error) {
	const what = "listing deliveries"
	if f.Limit < 0 {
		return nil, fmt.Errorf("%s: negative limit %d: %w", what, f.Limit, domain.ErrInvalid)
	}
	query := `SELECT ` + eventColumns + `, ` + deliveryColumns + `
		FROM event_deliveries d JOIN events e ON e.id = d.event_id
		WHERE e.project_id = $1 AND d.delivered_at = ''`
	if f.OnlyFailed {
		query += ` AND d.attempts > 0 AND d.last_error != ''`
	}
	return s.queryDeliveries(ctx, what, query+` ORDER BY e.id DESC, d.id DESC LIMIT $2`, projectID, limitArg(f.Limit))
}

// CountDeliveries counts the project's undelivered and failed deliveries.
func (s *Store) CountDeliveries(ctx context.Context, projectID int64) (event.DeliveryCounts, error) {
	var c event.DeliveryCounts
	err := s.q.QueryRow(ctx,
		`SELECT COUNT(*), COUNT(*) FILTER (WHERE d.attempts > 0 AND d.last_error != '')
		 FROM event_deliveries d JOIN events e ON e.id = d.event_id
		 WHERE e.project_id = $1 AND d.delivered_at = ''`, projectID).Scan(&c.Queued, &c.Failed)
	if err != nil {
		return event.DeliveryCounts{}, fmt.Errorf("counting deliveries: %w", err)
	}
	return c, nil
}
