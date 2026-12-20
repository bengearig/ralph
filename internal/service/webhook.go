package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
)

var secretEnvPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// AddWebhookInput is the input of AddWebhook. An empty EventTypes means every
// event type.
type AddWebhookInput struct {
	Name, URL, SecretEnv string
	EventTypes           []string
}

// WebhookView is a webhook subscription as callers see it. An empty Events
// means every event type.
type WebhookView struct {
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	SecretEnv string   `json:"secret_env"`
	Events    []string `json:"events"`
	Active    bool     `json:"active"`
	CreatedAt string   `json:"created_at"`
}

func webhookView(w webhook.Subscription) WebhookView {
	events := make([]string, len(w.EventTypes))
	for i, t := range w.EventTypes {
		events[i] = string(t)
	}
	return WebhookView{
		Name:      w.Name,
		URL:       w.URL,
		SecretEnv: w.SecretEnv,
		Events:    events,
		Active:    w.Active,
		CreatedAt: ts(w.CreatedAt),
	}
}

func validWebhookTypes(raw []string) ([]event.Type, error) {
	types := make([]event.Type, 0, len(raw))
	for _, r := range raw {
		t := event.Type(strings.TrimSpace(r))
		if !t.Valid() {
			valid := event.Types()
			names := make([]string, len(valid))
			for i, v := range valid {
				names[i] = string(v)
			}
			return nil, fmt.Errorf("%w: unknown event type %q; use one of %s", domain.ErrInvalid, r, strings.Join(names, ", "))
		}
		if !slices.Contains(types, t) {
			types = append(types, t)
		}
	}
	return types, nil
}

func validWebhookURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("%w: webhook URL %q must be an http or https URL with a host, such as https://example.com/hook", domain.ErrInvalid, raw)
	}
	return nil
}

// AddWebhook creates a subscription, active, for the project. It returns an
// error wrapping domain.ErrInvalid for a name that is not webhook.ValidName, a
// URL that is not http or https with a host, a secret variable name that is
// not an identifier or an unknown event type, and one wrapping
// store.ErrConflict for a name in use.
func (s *Service) AddWebhook(ctx context.Context, in AddWebhookInput) (WebhookView, error) {
	if !webhook.ValidName(in.Name) {
		return WebhookView{}, fmt.Errorf("%w: webhook name %q must be lowercase letters, digits and hyphens, start with a letter or digit and be at most 63 characters", domain.ErrInvalid, in.Name)
	}
	if err := validWebhookURL(in.URL); err != nil {
		return WebhookView{}, err
	}
	if !secretEnvPattern.MatchString(in.SecretEnv) {
		return WebhookView{}, fmt.Errorf("%w: secret variable name %q must start with a letter or underscore and hold only letters, digits and underscores", domain.ErrInvalid, in.SecretEnv)
	}
	types, err := validWebhookTypes(in.EventTypes)
	if err != nil {
		return WebhookView{}, err
	}
	var view WebhookView
	err = s.InTx(ctx, func(tx *Service) error {
		w := webhook.Subscription{
			ProjectID:  tx.projectID,
			Name:       in.Name,
			URL:        strings.TrimSpace(in.URL),
			SecretEnv:  in.SecretEnv,
			EventTypes: types,
			Active:     true,
		}
		if err := tx.store.CreateWebhook(ctx, &w); err != nil {
			return err
		}
		got, err := tx.store.GetWebhookByName(ctx, tx.projectID, in.Name)
		if err != nil {
			return err
		}
		view = webhookView(got)
		return nil
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return WebhookView{}, fmt.Errorf("%w: webhook %q already exists; choose another name", store.ErrConflict, in.Name)
		}
		return WebhookView{}, err
	}
	return view, nil
}

// ListWebhooks returns the project's subscriptions ordered by name.
func (s *Service) ListWebhooks(ctx context.Context) ([]WebhookView, error) {
	subs, err := s.store.ListWebhooks(ctx, s.projectID, false)
	if err != nil {
		return nil, err
	}
	views := make([]WebhookView, len(subs))
	for i, w := range subs {
		views[i] = webhookView(w)
	}
	return views, nil
}

// RemoveWebhook deletes the subscription and its deliveries. It returns
// store.ErrNotFound for an unknown name.
func (s *Service) RemoveWebhook(ctx context.Context, name string) error {
	return s.InTx(ctx, func(tx *Service) error {
		w, err := tx.webhookByName(ctx, name)
		if err != nil {
			return err
		}
		return tx.store.DeleteWebhook(ctx, w.ID)
	})
}

// SetWebhookActive turns the subscription on or off. It returns
// store.ErrNotFound for an unknown name.
func (s *Service) SetWebhookActive(ctx context.Context, name string, active bool) (WebhookView, error) {
	var view WebhookView
	err := s.InTx(ctx, func(tx *Service) error {
		w, err := tx.webhookByName(ctx, name)
		if err != nil {
			return err
		}
		if err := tx.store.SetWebhookActive(ctx, w.ID, active); err != nil {
			return err
		}
		w.Active = active
		view = webhookView(w)
		return nil
	})
	return view, err
}

func (s *Service) webhookByName(ctx context.Context, name string) (webhook.Subscription, error) {
	w, err := s.store.GetWebhookByName(ctx, s.projectID, name)
	if errors.Is(err, store.ErrNotFound) {
		return webhook.Subscription{}, fmt.Errorf("%w: no webhook named %q; list them with \"webhook list\"", store.ErrNotFound, name)
	}
	return w, err
}

// WebhookDeliveryView is the ledger row of one event sent to one webhook.
// DeliveredAt is empty until the delivery has succeeded.
type WebhookDeliveryView struct {
	Webhook     string `json:"webhook"`
	EventID     int64  `json:"event_id"`
	EventType   string `json:"event_type"`
	Attempts    int    `json:"attempts"`
	LastStatus  int    `json:"last_status"`
	LastError   string `json:"last_error"`
	Delivered   bool   `json:"delivered"`
	DeliveredAt string `json:"delivered_at"`
	UpdatedAt   string `json:"updated_at"`
}

// ListWebhookDeliveries returns the project's webhook deliveries, newest
// first, up to limit. An empty name means every webhook; an unknown name
// returns an error wrapping store.ErrNotFound. With onlyFailed it returns only
// the deliveries that were attempted and have not succeeded.
func (s *Service) ListWebhookDeliveries(ctx context.Context, name string, onlyFailed bool, limit int) ([]WebhookDeliveryView, error) {
	f := webhook.DeliveryFilter{OnlyFailed: onlyFailed, Limit: limit}
	if name != "" {
		w, err := s.webhookByName(ctx, name)
		if err != nil {
			return nil, err
		}
		f.SubscriptionID = w.ID
	}
	ds, err := s.store.ListWebhookDeliveries(ctx, s.projectID, f)
	if err != nil {
		return nil, err
	}
	views := make([]WebhookDeliveryView, len(ds))
	for i, d := range ds {
		views[i] = WebhookDeliveryView{
			Webhook:     d.SubscriptionName,
			EventID:     d.EventID,
			EventType:   string(d.EventType),
			Attempts:    d.Attempts,
			LastStatus:  d.LastStatus,
			LastError:   d.LastError,
			Delivered:   !d.DeliveredAt.IsZero(),
			DeliveredAt: tsIfSet(d.DeliveredAt),
			UpdatedAt:   ts(d.UpdatedAt),
		}
	}
	return views, nil
}

// WebhookByName returns the named subscription, or an error wrapping
// store.ErrNotFound.
func (s *Service) WebhookByName(ctx context.Context, name string) (webhook.Subscription, error) {
	return s.webhookByName(ctx, name)
}
