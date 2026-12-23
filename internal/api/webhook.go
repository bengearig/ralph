package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

func (s *server) webhookRoutes() {
	const all, one, deliveries = "/webhooks", "/webhooks/{name}", "/webhook-deliveries"
	s.handleProject(http.MethodGet, all, domain.RoleRead, pageParams(), false, s.serviced(s.listWebhooks))
	s.handleProjectAdmin(http.MethodPost, all, nil, true, s.serviced(s.addWebhook))
	s.handleProjectAdmin(http.MethodPost, one+"/activate", nil, false, s.serviced(s.setWebhookActive(true)))
	s.handleProjectAdmin(http.MethodPost, one+"/deactivate", nil, false, s.serviced(s.setWebhookActive(false)))
	s.handleProjectAdmin(http.MethodDelete, one, nil, false, s.serviced(s.removeWebhook))
	s.handleProjectAdmin(http.MethodPost, one+"/test", nil, false, s.serviced(s.testWebhook))
	s.handleProject(http.MethodGet, deliveries, domain.RoleRead, pageParams("webhook", "only_failed"), false,
		s.serviced(s.listWebhookDeliveries))
	s.handleProject(http.MethodPost, one+"/deliveries/{event_id}/retry", domain.RoleWrite, nil, false,
		s.serviced(s.retryWebhookDelivery))
}

func (s *server) listWebhooks(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	p, err := parsePage(r, "webhooks")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	views, err := svc.ListWebhooks(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v service.WebhookView) string { return v.Name })
}

func (s *server) addWebhook(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	var body struct {
		Name      string   `json:"name"`
		URL       string   `json:"url"`
		SecretEnv string   `json:"secret_env"`
		Events    []string `json:"events"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	for _, f := range []struct{ name, value string }{
		{"name", body.Name}, {"url", body.URL}, {"secret_env", body.SecretEnv},
	} {
		if f.value == "" {
			s.fail(w, r, errRequired(f.name))
			return
		}
	}
	v, err := svc.AddWebhook(r.Context(), service.AddWebhookInput{
		Name: body.Name, URL: body.URL, SecretEnv: body.SecretEnv, EventTypes: body.Events,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.logWebhook(r, "webhook added", v.Name)
	s.writeJSON(w, r, http.StatusCreated, v)
}

func (s *server) setWebhookActive(active bool) serviceHandler {
	msg := "webhook deactivated"
	if active {
		msg = "webhook activated"
	}
	return func(w http.ResponseWriter, r *http.Request, svc *service.Service) {
		v, err := svc.SetWebhookActive(r.Context(), r.PathValue("name"), active)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.logWebhook(r, msg, v.Name)
		s.writeJSON(w, r, http.StatusOK, v)
	}
}

func (s *server) removeWebhook(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	name := r.PathValue("name")
	if err := svc.RemoveWebhook(r.Context(), name); err != nil {
		s.fail(w, r, err)
		return
	}
	s.logWebhook(r, "webhook removed", name)
	w.WriteHeader(http.StatusNoContent)
}

// testWebhook answers 200 for a ping that could not be delivered, as the
// request itself was served.
func (s *server) testWebhook(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	name := r.PathValue("name")
	res, err := svc.PingWebhook(r.Context(), name, s.sender, s.env)
	if unset, ok := errors.AsType[*service.SecretUnsetError](err); ok {
		res.Err, err = unset, nil
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.logWebhook(r, "webhook tested", name)
	s.writeJSON(w, r, http.StatusOK, service.NewWebhookTestView(name, res))
}

// logWebhook records who managed a webhook. The URL is left out, as it can hold
// credentials.
func (s *server) logWebhook(r *http.Request, msg, name string) {
	p, _ := principal(r.Context())
	s.log.InfoContext(r.Context(), msg, "project", r.PathValue("slug"), "webhook", name,
		"by", p.Name, "request_id", requestID(r.Context()))
}

func (s *server) listWebhookDeliveries(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	p, err := parsePage(r, "webhook-deliveries")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	onlyFailed, err := boolParam(r, "only_failed")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	query := r.URL.Query()
	name := query.Get("webhook")
	if query.Has("webhook") && name == "" {
		s.fail(w, r, fmt.Errorf("%w: webhook must name a webhook", domain.ErrInvalid))
		return
	}
	// One more than the page shows that there is a next one.
	limit := p.limit + 1
	var from int64
	if p.after != nil {
		var ok bool
		if from, ok = parseNumber(*p.after); !ok {
			s.fail(w, r, errCursor())
			return
		}
		// The listing starts with the cursor's delivery, so that one which does
		// not pass the filters is refused.
		limit++
	}
	views, err := svc.ListWebhookDeliveriesFrom(r.Context(), name, onlyFailed, from, limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writePage(s, w, r, p, views, func(v service.WebhookDeliveryView) string { return strconv.FormatInt(v.ID, 10) })
}

func (s *server) retryWebhookDelivery(w http.ResponseWriter, r *http.Request, svc *service.Service) {
	eventID, ok := parseNumber(r.PathValue("event_id"))
	if !ok {
		s.fail(w, r, errEventID(r.PathValue("event_id")))
		return
	}
	v, err := svc.RetryWebhookDelivery(r.Context(), r.PathValue("name"), eventID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeJSON(w, r, http.StatusOK, v)
}
