package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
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
// means every event type. URL is masked, as a secret can sit in its path.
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
		URL:       maskWebhookURL(w.URL),
		SecretEnv: w.SecretEnv,
		Events:    events,
		Active:    w.Active,
		CreatedAt: ts(w.CreatedAt),
	}
}

// maskWebhookURL keeps the scheme and host of a stored URL, with /*** in place
// of anything after them.
func maskWebhookURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return "***"
	}
	shown := u.Scheme + "://" + u.Host
	path := u.EscapedPath()
	if (path != "" && path != "/") || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		shown += "/***"
	}
	return shown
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

// validWebhookURL never quotes raw or a parse error, which can hold a secret.
func validWebhookURL(raw string) error {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("%w: webhook URL must be an http or https URL with a host, such as https://example.com/hook", domain.ErrInvalid)
	}
	// url.Parse does not record an empty fragment.
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return fmt.Errorf("%w: webhook URL must not hold a user name, a password, a query or a fragment", domain.ErrInvalid)
	}
	return nil
}

// AddWebhook creates a subscription, active, for the project. It returns an
// error wrapping domain.ErrInvalid for a URL that is not http or https with a
// host or that holds user information, a query or a fragment, a name that is
// not webhook.ValidName, a secret variable name that is not an identifier or an
// unknown event type, and one wrapping store.ErrConflict for a name in use.
func (s *Service) AddWebhook(ctx context.Context, in AddWebhookInput) (WebhookView, error) {
	// Before the name, whose error quotes it: swapped arguments put the URL there.
	if err := validWebhookURL(in.URL); err != nil {
		return WebhookView{}, err
	}
	if !webhook.ValidName(in.Name) {
		return WebhookView{}, fmt.Errorf("%w: webhook name %q must be lowercase letters, digits and hyphens, start with a letter or digit and be at most 63 characters", domain.ErrInvalid, in.Name)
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
	// ID is the ledger row's, by which a listing is resumed.
	ID          int64  `json:"-"`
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
	return s.ListWebhookDeliveriesFrom(ctx, name, onlyFailed, 0, limit)
}

// ListWebhookDeliveriesFrom is ListWebhookDeliveries starting at the delivery
// with the ID fromID, which is included; 0 means at the newest.
func (s *Service) ListWebhookDeliveriesFrom(ctx context.Context, name string, onlyFailed bool, fromID int64, limit int) ([]WebhookDeliveryView, error) {
	f := webhook.DeliveryFilter{OnlyFailed: onlyFailed, Limit: limit, MaxID: fromID}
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
		views[i] = webhookDeliveryView(d)
	}
	return views, nil
}

func webhookDeliveryView(d webhook.Delivery) WebhookDeliveryView {
	return WebhookDeliveryView{
		ID:          d.ID,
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

// RetryWebhookDelivery makes an undelivered delivery due now, for the next
// processor pass to send. The queue holds one row per event, so the event's
// other failed webhooks are sent with it. It returns store.ErrNotFound for an
// unknown name or an event with no delivery to the webhook, and
// store.ErrConflict for a delivery that succeeded, that belongs to an inactive
// webhook or that is no longer queued.
func (s *Service) RetryWebhookDelivery(ctx context.Context, name string, eventID int64) (WebhookDeliveryView, error) {
	var view WebhookDeliveryView
	err := s.InTx(ctx, func(tx *Service) error {
		w, err := tx.webhookByName(ctx, name)
		if err != nil {
			return err
		}
		d, found, err := tx.store.GetWebhookDelivery(ctx, eventID, w.ID)
		switch {
		case err != nil:
			return err
		case !found:
			return fmt.Errorf("%w: webhook %q has no delivery of event %d", store.ErrNotFound, name, eventID)
		case !d.DeliveredAt.IsZero():
			return fmt.Errorf("%w: event %d was already delivered to webhook %q", store.ErrConflict, eventID, name)
		case !w.Active:
			// The processor would skip it and drop the event from its queue.
			return fmt.Errorf("%w: webhook %q is inactive; activate it first", store.ErrConflict, name)
		}
		err = tx.store.UpdateDeliveryDue(ctx, tx.projectID, eventID, webhook.NotifierName, tx.now().UTC())
		if errors.Is(err, store.ErrNotFound) {
			// Queueing it again would also send it to webhooks that were added
			// or inactive when it was first sent.
			return fmt.Errorf("%w: event %d is no longer queued for webhooks, so it is not sent again", store.ErrConflict, eventID)
		}
		if err != nil {
			return err
		}
		view = webhookDeliveryView(d)
		return nil
	})
	return view, err
}

// SecretUnsetError is a webhook whose secret variable is not set or is empty.
type SecretUnsetError struct{ Variable, Webhook string }

func (e *SecretUnsetError) Error() string {
	return fmt.Sprintf("environment variable %s, the secret of webhook %s, is not set or is empty", e.Variable, e.Webhook)
}

// WebhookTestView is the outcome of a test ping. Status is 0 when no response
// arrived.
type WebhookTestView struct {
	Webhook string `json:"webhook"`
	OK      bool   `json:"ok"`
	Status  int    `json:"status"`
	Error   string `json:"error"`
}

// NewWebhookTestView is the view of the result of a test ping to the webhook.
func NewWebhookTestView(name string, res webhook.Result) WebhookTestView {
	v := WebhookTestView{Webhook: name, OK: res.Err == nil, Status: res.Status}
	if res.Err != nil {
		v.Error = res.Err.Error()
	}
	return v
}

// PingWebhook sends a webhook.ping event to the named webhook, active or not,
// signed with the secret env holds, and records nothing. The result is the
// receiver's answer or the failure to get one. The error is for a ping that
// was not sent: store.ErrNotFound, ErrArchived or a *SecretUnsetError.
func (s *Service) PingWebhook(ctx context.Context, name string, sender *webhook.Sender, env func(string) (string, bool)) (webhook.Result, error) {
	sub, err := s.webhookByName(ctx, name)
	if err != nil {
		return webhook.Result{}, err
	}
	if err := s.CheckProjectWritable(ctx); err != nil {
		return webhook.Result{}, err
	}
	secret, _ := env(sub.SecretEnv)
	if secret == "" {
		return webhook.Result{}, &SecretUnsetError{Variable: sub.SecretEnv, Webhook: sub.Name}
	}
	now := sender.Now().UTC()
	ping := event.Event{
		Type:      "webhook.ping",
		Version:   1,
		ProjectID: s.projectID,
		Payload:   []byte(`{"message":"ping from ralph"}`),
		CreatedAt: now,
	}
	return sender.Send(ctx, sub, secret, ping, "ping-"+strconv.FormatInt(now.Unix(), 10)), nil
}

// WebhookByName returns the named subscription, or an error wrapping
// store.ErrNotFound.
func (s *Service) WebhookByName(ctx context.Context, name string) (webhook.Subscription, error) {
	return s.webhookByName(ctx, name)
}
