package webhook

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
)

// NotifierName is the consumer name of the webhook notifier.
const NotifierName = "webhooks"

// Store is the part of the store the notifier uses. It is declared here
// because the store package imports this one; the store implements it.
type Store interface {
	ListWebhooks(ctx context.Context, projectID int64, activeOnly bool) ([]Subscription, error)
	GetWebhookDelivery(ctx context.Context, eventID, subscriptionID int64) (d Delivery, found bool, err error)
	SaveWebhookDelivery(ctx context.Context, d *Delivery) error
}

// Notifier sends each event to the project's matching subscriptions and keeps
// a ledger row per event and subscription.
type Notifier struct {
	Store     Store
	ProjectID int64
	Sender    *Sender
	// Env looks a secret up by the variable name a subscription holds.
	Env func(name string) (string, bool)
	Now func() time.Time
}

// New returns a Notifier, defaulting Now to the current time in UTC.
func New(n Notifier) (*Notifier, error) {
	switch {
	case n.Store == nil:
		return nil, fmt.Errorf("%w: webhook notifier needs a store", domain.ErrInvalid)
	case n.ProjectID == 0:
		return nil, fmt.Errorf("%w: webhook notifier needs a project", domain.ErrInvalid)
	case n.Sender == nil:
		return nil, fmt.Errorf("%w: webhook notifier needs a sender", domain.ErrInvalid)
	case n.Env == nil:
		return nil, fmt.Errorf("%w: webhook notifier needs an environment lookup", domain.ErrInvalid)
	}
	if n.Now == nil {
		n.Now = func() time.Time { return time.Now().UTC() }
	}
	return &n, nil
}

// Name returns the consumer name.
func (n *Notifier) Name() string { return NotifierName }

// Types returns nil: the notifier receives every type and each subscription filters.
func (n *Notifier) Types() []event.Type { return nil }

// Notify sends e to every active, matching subscription not yet delivered. It
// goes on after a failure and then returns one error naming the failed
// subscriptions, so a retry resends only to those.
func (n *Notifier) Notify(ctx context.Context, e event.Event) error {
	subs, err := n.Store.ListWebhooks(ctx, n.ProjectID, true)
	if err != nil {
		return fmt.Errorf("list webhooks: %w", err)
	}
	var failed []string
	for _, sub := range subs {
		if !event.Matches(sub.EventTypes, e.Type) {
			continue
		}
		prev, found, err := n.Store.GetWebhookDelivery(ctx, e.ID, sub.ID)
		if err != nil {
			return fmt.Errorf("webhook %s: %w", sub.Name, err)
		}
		if found && !prev.DeliveredAt.IsZero() {
			continue
		}
		var res Result
		if secret, ok := n.Env(sub.SecretEnv); ok && secret != "" {
			res = n.Sender.Send(ctx, sub, secret, e, DeliveryID(e.ID, sub.ID))
		} else {
			res.Err = fmt.Errorf("environment variable %s is not set", sub.SecretEnv)
		}
		now := n.Now()
		d := ledgerRow(prev, found, e, sub)
		d.Attempts = prev.Attempts + 1
		d.LastStatus = res.Status
		d.LastError = ""
		d.UpdatedAt = now
		if res.Err != nil {
			// The text can quote a binary or cut-off response body.
			d.LastError = strings.ReplaceAll(strings.ToValidUTF8(res.Err.Error(), "\uFFFD"), "\x00", "")
			failed = append(failed, fmt.Sprintf("%s (%s)", sub.Name, shortReason(res, sub)))
		} else {
			d.DeliveredAt = now
		}
		if err := n.Store.SaveWebhookDelivery(ctx, &d); err != nil {
			return fmt.Errorf("webhook %s: save delivery: %w", sub.Name, err)
		}
	}
	if len(failed) > 0 {
		return errors.New("webhooks failed: " + strings.Join(failed, ", "))
	}
	return nil
}

// ledgerRow starts the ledger row for e and sub, keeping the stored row's identity.
func ledgerRow(prev Delivery, found bool, e event.Event, sub Subscription) Delivery {
	if found {
		return prev
	}
	return Delivery{EventID: e.ID, SubscriptionID: sub.ID, SubscriptionName: sub.Name, EventType: e.Type}
}

func shortReason(res Result, sub Subscription) string {
	if res.Status != 0 {
		return fmt.Sprintf("HTTP %d", res.Status)
	}
	return strings.TrimPrefix(res.Err.Error(), "webhook "+sub.Name+": ")
}
