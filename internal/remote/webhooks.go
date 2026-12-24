package remote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
)

// defaultDeliveryLimit is what the service lists when given no limit.
const defaultDeliveryLimit = 50

// webhookPath is the path of a webhook. A name no path can hold is no
// webhook's.
func webhookPath(name string) (string, error) {
	if !isSegment(name) {
		return "", fmt.Errorf("%w: no webhook named %q; list them with \"webhook list\"", store.ErrNotFound, name)
	}
	return "/webhooks/" + url.PathEscape(name), nil
}

// AddWebhook subscribes a webhook.
func (c *Client) AddWebhook(ctx context.Context, in service.AddWebhookInput) (service.WebhookView, error) {
	return fetch[service.WebhookView](ctx, c, request{method: http.MethodPost, path: "/webhooks", kind: webhookAdminRoute, body: struct {
		Name      string   `json:"name"`
		URL       string   `json:"url"`
		SecretEnv string   `json:"secret_env"`
		Events    []string `json:"events,omitempty"`
	}{in.Name, in.URL, in.SecretEnv, in.EventTypes}})
}

// ListWebhooks returns the project's webhooks.
func (c *Client) ListWebhooks(ctx context.Context) ([]service.WebhookView, error) {
	return listAll[service.WebhookView](ctx, c, "/webhooks", nil)
}

// RemoveWebhook removes a webhook.
func (c *Client) RemoveWebhook(ctx context.Context, name string) error {
	path, err := webhookPath(name)
	if err != nil {
		return err
	}
	_, err = c.do(ctx, request{method: http.MethodDelete, path: path, kind: webhookAdminRoute}, nil)
	return err
}

// SetWebhookActive activates or deactivates a webhook.
func (c *Client) SetWebhookActive(ctx context.Context, name string, active bool) (service.WebhookView, error) {
	path, err := webhookPath(name)
	if err != nil {
		return service.WebhookView{}, err
	}
	action := "/deactivate"
	if active {
		action = "/activate"
	}
	return fetch[service.WebhookView](ctx, c, request{method: http.MethodPost, path: path + action, kind: webhookAdminRoute})
}

// ListWebhookDeliveries returns up to limit deliveries, newest first.
func (c *Client) ListWebhookDeliveries(ctx context.Context, name string, onlyFailed bool, limit int) ([]service.WebhookDeliveryView, error) {
	switch {
	case limit < 0:
		return nil, newError(fmt.Sprintf("invalid input: negative limit %d", limit), domain.ErrInvalid)
	case limit == 0:
		limit = defaultDeliveryLimit
	}
	q := url.Values{}
	if name != "" {
		q.Set("webhook", name)
	}
	if onlyFailed {
		q.Set("only_failed", strconv.FormatBool(true))
	}
	return listUpTo[service.WebhookDeliveryView](ctx, c, "/webhook-deliveries", q, limit)
}

// PingWebhook has the server send a test ping, with its own sender and
// environment.
func (c *Client) PingWebhook(ctx context.Context, name string, _ *webhook.Sender, _ func(string) (string, bool)) (webhook.Result, error) {
	path, err := webhookPath(name)
	if err != nil {
		return webhook.Result{}, err
	}
	v, err := fetch[service.WebhookTestView](ctx, c, request{method: http.MethodPost, path: path + "/test", kind: webhookAdminRoute})
	if err != nil {
		return webhook.Result{}, err
	}
	res := webhook.Result{Status: v.Status}
	if !v.OK && v.Status == 0 {
		if err := c.secretUnset(ctx, name, v.Error); err != nil {
			return webhook.Result{}, err
		}
	}
	if !v.OK {
		res.Err = errors.New(c.redact(v.Error))
	}
	return res, nil
}

// secretUnset returns the error behind a ping that was not sent for want of the
// webhook's secret, which the server answers as a failed delivery, or nil.
func (c *Client) secretUnset(ctx context.Context, name, message string) error {
	hooks, err := c.ListWebhooks(ctx)
	if err != nil {
		return err
	}
	for _, h := range hooks {
		unset := &service.SecretUnsetError{Variable: h.SecretEnv, Webhook: h.Name}
		if h.Name == name && message == c.redact(unset.Error()) {
			return unset
		}
	}
	return nil
}
