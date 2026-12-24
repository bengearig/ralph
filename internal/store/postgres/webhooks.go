package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
)

const defaultWebhookDeliveryLimit = 50

const webhookColumns = `w.id, w.project_id, w.name, w.url, w.secret_env, w.event_types, w.active, w.created_at`

func scanWebhook(row pgx.Row) (webhook.Subscription, error) {
	var w webhook.Subscription
	var types, created string
	if err := row.Scan(&w.ID, &w.ProjectID, &w.Name, &w.URL, &w.SecretEnv, &types, &w.Active, &created); err != nil {
		return webhook.Subscription{}, err
	}
	w.EventTypes = []event.Type{}
	if err := json.Unmarshal([]byte(types), &w.EventTypes); err != nil {
		return webhook.Subscription{}, fmt.Errorf("parsing stored event types %q: %w", types, err)
	}
	var err error
	if w.CreatedAt, err = parseTime(created); err != nil {
		return webhook.Subscription{}, err
	}
	return w, nil
}

const webhookDeliveryColumns = `d.id, d.event_id, d.subscription_id, w.name, e.type, d.attempts, d.last_status, d.last_error, d.delivered_at, d.updated_at`

const webhookDeliveryFrom = ` FROM webhook_deliveries d
	JOIN webhook_subscriptions w ON w.id = d.subscription_id
	JOIN events e ON e.id = d.event_id`

func scanWebhookDelivery(row pgx.Row) (webhook.Delivery, error) {
	var d webhook.Delivery
	var typ, delivered, updated string
	if err := row.Scan(&d.ID, &d.EventID, &d.SubscriptionID, &d.SubscriptionName, &typ, &d.Attempts, &d.LastStatus,
		&d.LastError, &delivered, &updated); err != nil {
		return webhook.Delivery{}, err
	}
	d.EventType = event.Type(typ)
	var err error
	if d.DeliveredAt, err = parseOptionalTime(delivered); err != nil {
		return webhook.Delivery{}, err
	}
	if d.UpdatedAt, err = parseTime(updated); err != nil {
		return webhook.Delivery{}, err
	}
	return d, nil
}

// CreateWebhook stores the subscription.
func (s *Store) CreateWebhook(ctx context.Context, w *webhook.Subscription) error {
	what := fmt.Sprintf("creating webhook %q", w.Name)
	switch {
	case !webhook.ValidName(w.Name):
		return fmt.Errorf("%s: invalid name: %w", what, domain.ErrInvalid)
	case w.URL == "":
		return fmt.Errorf("%s: empty URL: %w", what, domain.ErrInvalid)
	case w.SecretEnv == "":
		return fmt.Errorf("%s: empty secret environment variable: %w", what, domain.ErrInvalid)
	}
	for _, t := range w.EventTypes {
		if !t.Valid() {
			return fmt.Errorf("%s: unknown event type %q: %w", what, t, domain.ErrInvalid)
		}
	}
	if err := checkText(what, w.URL, w.SecretEnv); err != nil {
		return err
	}
	types := w.EventTypes
	if types == nil {
		types = []event.Type{}
	}
	encoded, err := json.Marshal(types)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	var id int64
	var created time.Time
	err = s.write(ctx, func(tx *Store) error {
		created = createdOr(w.CreatedAt, time.Now())
		return mapError(tx.q.QueryRow(ctx,
			`INSERT INTO webhook_subscriptions (project_id, name, url, secret_env, event_types, active, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
			w.ProjectID, w.Name, w.URL, w.SecretEnv, string(encoded), w.Active, formatTime(created)).Scan(&id), what, false)
	})
	if err != nil {
		return err
	}
	w.ID, w.EventTypes, w.CreatedAt = id, types, created
	return nil
}

// ListWebhooks returns the project's subscriptions ordered by name.
func (s *Store) ListWebhooks(ctx context.Context, projectID int64, activeOnly bool) ([]webhook.Subscription, error) {
	const what = "listing webhooks"
	query := `SELECT ` + webhookColumns + ` FROM webhook_subscriptions w WHERE w.project_id = $1`
	if activeOnly {
		query += ` AND w.active`
	}
	rows, err := s.q.Query(ctx, query+` ORDER BY w.name`, projectID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer rows.Close()
	out := []webhook.Subscription{}
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// GetWebhookByName returns the project's subscription with the name.
func (s *Store) GetWebhookByName(ctx context.Context, projectID int64, name string) (webhook.Subscription, error) {
	if !holdable(name) {
		return webhook.Subscription{}, fmt.Errorf("getting webhook: %w", store.ErrNotFound)
	}
	w, err := scanWebhook(s.q.QueryRow(ctx,
		`SELECT `+webhookColumns+` FROM webhook_subscriptions w WHERE w.project_id = $1 AND w.name = $2`, projectID, name))
	if err != nil {
		return webhook.Subscription{}, mapError(err, fmt.Sprintf("getting webhook %q", name), false)
	}
	return w, nil
}

// SetWebhookActive turns the subscription on or off.
func (s *Store) SetWebhookActive(ctx context.Context, id int64, active bool) error {
	return s.setColumns(ctx, fmt.Sprintf("setting webhook %d active", id),
		`UPDATE webhook_subscriptions SET active = $1 WHERE id = $2`, active, id)
}

// DeleteWebhook removes the subscription and its deliveries.
func (s *Store) DeleteWebhook(ctx context.Context, id int64) error {
	return s.setColumns(ctx, fmt.Sprintf("deleting webhook %d", id),
		`DELETE FROM webhook_subscriptions WHERE id = $1`, id)
}

// GetWebhookDelivery returns the ledger row of the event and subscription.
func (s *Store) GetWebhookDelivery(ctx context.Context, eventID, subscriptionID int64) (webhook.Delivery, bool, error) {
	d, err := scanWebhookDelivery(s.q.QueryRow(ctx,
		`SELECT `+webhookDeliveryColumns+webhookDeliveryFrom+` WHERE d.event_id = $1 AND d.subscription_id = $2`,
		eventID, subscriptionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return webhook.Delivery{}, false, nil
	}
	if err != nil {
		return webhook.Delivery{}, false, fmt.Errorf("getting webhook delivery of event %d to subscription %d: %w", eventID, subscriptionID, err)
	}
	return d, true, nil
}

// SaveWebhookDelivery inserts or updates the ledger row of the event and
// subscription. It takes no write lock.
func (s *Store) SaveWebhookDelivery(ctx context.Context, d *webhook.Delivery) error {
	what := fmt.Sprintf("saving webhook delivery of event %d to subscription %d", d.EventID, d.SubscriptionID)
	if err := checkText(what, d.LastError); err != nil {
		return err
	}
	updated := createdOr(d.UpdatedAt, time.Now())
	var delivered string
	if !d.DeliveredAt.IsZero() {
		delivered = formatTime(d.DeliveredAt)
	}
	var id int64
	err := s.savepoint(ctx, func(tx *Store) error {
		return mapError(tx.q.QueryRow(ctx,
			`INSERT INTO webhook_deliveries (event_id, subscription_id, attempts, last_status, last_error, delivered_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7)
			 ON CONFLICT (event_id, subscription_id) DO UPDATE SET
			   attempts = excluded.attempts, last_status = excluded.last_status, last_error = excluded.last_error,
			   delivered_at = excluded.delivered_at, updated_at = excluded.updated_at
			 RETURNING id`,
			d.EventID, d.SubscriptionID, d.Attempts, d.LastStatus, d.LastError, delivered, formatTime(updated)).Scan(&id), what, false)
	})
	if err != nil {
		return err
	}
	d.ID, d.UpdatedAt = id, updated
	return nil
}

// ListWebhookDeliveries returns the project's ledger rows, newest first.
func (s *Store) ListWebhookDeliveries(ctx context.Context, projectID int64, f webhook.DeliveryFilter) ([]webhook.Delivery, error) {
	const what = "listing webhook deliveries"
	if f.Limit < 0 {
		return nil, fmt.Errorf("%s: negative limit %d: %w", what, f.Limit, domain.ErrInvalid)
	}
	limit := f.Limit
	if limit == 0 {
		limit = defaultWebhookDeliveryLimit
	}
	var args queryArgs
	query := `SELECT ` + webhookDeliveryColumns + webhookDeliveryFrom +
		` WHERE w.project_id = ` + args.add(projectID) + ` AND e.project_id = w.project_id`
	if f.SubscriptionID != 0 {
		query += ` AND d.subscription_id = ` + args.add(f.SubscriptionID)
	}
	if f.OnlyFailed {
		query += ` AND d.delivered_at = '' AND d.attempts > 0`
	}
	if f.MaxID != 0 {
		query += ` AND d.id <= ` + args.add(f.MaxID)
	}
	query += ` ORDER BY d.id DESC LIMIT ` + args.add(limit)
	rows, err := s.q.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer rows.Close()
	out := []webhook.Delivery{}
	for rows.Next() {
		d, err := scanWebhookDelivery(rows)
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
