package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/webhook"
)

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
