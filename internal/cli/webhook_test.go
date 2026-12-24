package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
)

func TestWebhookAddAndList(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)

	if out := e.mustRun("webhook", "add", "alerts", "https://example.com/hook", "--secret-env", "ALERT_SECRET"); !strings.Contains(out, "alerts") {
		t.Errorf("add output = %q", out)
	}
	if !strings.Contains(e.errOut.String(), "ALERT_SECRET") || !strings.Contains(e.errOut.String(), "deliveries will fail") {
		t.Errorf("stderr = %q, want a warning that ALERT_SECRET is unset", e.errOut.String())
	}

	out := e.mustRun("webhook", "list")
	for _, h := range []string{"NAME", "URL", "EVENTS", "ACTIVE", "SECRET_ENV"} {
		if !strings.Contains(out, h) {
			t.Errorf("list lacks column %s:\n%s", h, out)
		}
	}
	row := strings.Fields(out)
	if !strings.Contains(out, "alerts") || !strings.Contains(strings.Join(row, " "), "https://example.com/*** all yes ALERT_SECRET") {
		t.Errorf("list row wrong:\n%s", out)
	}

	var views []service.WebhookView
	e.mustJSON(&views, "webhook", "list")
	if len(views) != 1 || views[0].Name != "alerts" || len(views[0].Events) != 0 || !views[0].Active {
		t.Errorf("json = %+v", views)
	}

	_, err := e.run("webhook", "add", "other", "https://example.com/o")
	if err == nil || !strings.Contains(err.Error(), "secret-env") {
		t.Errorf("add without --secret-env: %v, want a message naming the flag", err)
	}

	e.rt.Environ = []string{"SET_SECRET=x"}
	e.mustRun("webhook", "add", "set", "https://example.com/s", "--secret-env", "SET_SECRET", "--event", "task.created", "--event", "task.updated")
	if e.errOut.Len() != 0 {
		t.Errorf("stderr = %q, want no warning when the variable is set", e.errOut.String())
	}
	var v service.WebhookView
	e.mustJSON(&v, "webhook", "disable", "set")
	if v.Active || len(v.Events) != 2 {
		t.Errorf("disabled = %+v", v)
	}
}

func TestWebhookURLsAreMasked(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	const url, masked = "https://example.com:8443/services/k3y-9f", "https://example.com:8443/***"
	run := func(args ...string) {
		t.Helper()
		out := e.mustRun(args...)
		if !strings.Contains(out, masked) || strings.Contains(out+e.errOut.String(), "k3y-9f") {
			t.Errorf("%v output:\n%s%s", args, out, e.errOut.String())
		}
	}
	for _, format := range [][]string{nil, {"--json"}} {
		run(append([]string{"webhook", "add", "alerts", url, "--secret-env", "S"}, format...)...)
		for _, args := range [][]string{{"list"}, {"disable", "alerts"}, {"enable", "alerts"}} {
			run(append(append([]string{"webhook"}, args...), format...)...)
		}
		e.mustRun("webhook", "remove", "alerts", "--yes")
	}
}

func TestWebhookRemoveConfirms(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("webhook", "add", "alerts", "https://example.com/hook", "--secret-env", "S")

	if _, err := e.run("webhook", "remove", "alerts"); err == nil {
		t.Fatal("remove without --yes on a non-terminal succeeded")
	}
	var views []service.WebhookView
	e.mustJSON(&views, "webhook", "list")
	if len(views) != 1 {
		t.Fatalf("webhook removed without confirmation: %+v", views)
	}

	if out := e.mustRun("webhook", "disable", "alerts"); !strings.Contains(out, "no") {
		t.Errorf("disable output = %q", out)
	}
	if out := e.mustRun("webhook", "enable", "alerts"); !strings.Contains(out, "yes") {
		t.Errorf("enable output = %q", out)
	}

	e.mustRun("webhook", "remove", "alerts", "--yes")
	e.mustJSON(&views, "webhook", "list")
	if len(views) != 0 {
		t.Errorf("list after remove = %+v", views)
	}
	if _, err := e.run("webhook", "remove", "alerts", "--yes"); err == nil {
		t.Error("removing an unknown webhook succeeded")
	}
}

func TestWebhookDeliversEndToEnd(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.rt.Environ = []string{"ALERT_SECRET=s3cret"}
	var (
		mu    sync.Mutex
		types []string
		sigOK = true
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		types = append(types, r.Header.Get("X-Ralph-Event"))
		ts := r.Header.Get("X-Ralph-Timestamp")
		sigOK = sigOK && r.Header.Get("X-Ralph-Signature") == webhook.Sign([]byte("s3cret"), ts, body)
	}))
	t.Cleanup(srv.Close)

	e.mustRun("initiative", "create", "Alpha")
	e.mustRun("milestone", "create", "I-1", "First")
	e.mustRun("webhook", "add", "alerts", srv.URL, "--secret-env", "ALERT_SECRET", "--event", "task.created")
	e.mustRun("process", "--once")
	e.mustRun("task", "create", "M-1", "Work", "--description", "d", "--criteria", "c")
	e.mustRun("task", "update", "T-1", "--title", "Renamed")
	e.mustRun("process", "--once")

	mu.Lock()
	defer mu.Unlock()
	if len(types) != 1 || types[0] != string(event.TaskCreated) || !sigOK {
		t.Errorf("received %v (signatures ok: %v), want one %s", types, sigOK, event.TaskCreated)
	}
}

// seedWebhookDelivery appends an event to the project and saves its ledger row
// for the named webhook, returning the event's ID.
func (e *planEnv) seedWebhookDelivery(name string, typ event.Type, mutate func(*webhook.Delivery)) int64 {
	e.t.Helper()
	ctx := context.Background()
	a, err := openApp(ctx, e.rt, globalFlags(e.t, e.rt))
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() {
		if err := a.Close(); err != nil {
			e.t.Error(err)
		}
	}()
	ev := event.Event{ProjectID: a.local.project.Project.ID, Type: typ, Version: 1, Kind: "task", ResourceID: 1, Payload: []byte(`{}`)}
	if err := a.local.st.AppendEvent(ctx, &ev); err != nil {
		e.t.Fatal(err)
	}
	if err := a.local.st.SetConsumerMark(ctx, a.local.project.Project.ID, webhook.NotifierName, ev.ID); err != nil {
		e.t.Fatal(err)
	}
	sub, err := a.local.st.GetWebhookByName(ctx, a.local.project.Project.ID, name)
	if err != nil {
		e.t.Fatal(err)
	}
	d := webhook.Delivery{EventID: ev.ID, SubscriptionID: sub.ID, UpdatedAt: time.Date(2026, 12, 20, 14, 2, 10, 0, time.UTC)}
	mutate(&d)
	if err := a.local.st.SaveWebhookDelivery(ctx, &d); err != nil {
		e.t.Fatal(err)
	}
	return ev.ID
}

func (e *planEnv) ledgerSize() int {
	e.t.Helper()
	var views []service.WebhookDeliveryView
	e.mustJSON(&views, "webhook", "deliveries", "--limit", "1000")
	return len(views)
}

func TestWebhookDeliveries(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.mustRun("webhook", "add", "alerts", "https://example.com/a", "--secret-env", "S")
	e.mustRun("webhook", "add", "audit", "https://example.com/b", "--secret-env", "S")

	if out := e.mustRun("webhook", "deliveries"); out != "no deliveries\n" {
		t.Errorf("empty output = %q", out)
	}
	var none []service.WebhookDeliveryView
	e.mustJSON(&none, "webhook", "deliveries")
	if out := e.mustRun("webhook", "deliveries", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("empty json = %q, want []", out)
	}

	delivered := time.Date(2026, 12, 20, 14, 2, 10, 0, time.UTC)
	id1 := e.seedWebhookDelivery("alerts", event.TaskCreated, func(d *webhook.Delivery) {
		d.Attempts, d.LastStatus, d.DeliveredAt = 1, 204, delivered
	})
	id2 := e.seedWebhookDelivery("audit", event.TaskUpdated, func(d *webhook.Delivery) {
		d.Attempts, d.LastStatus, d.LastError = 3, 500, "webhook audit: HTTP 500: boom"
	})
	id3 := e.seedWebhookDelivery("alerts", event.TaskDeleted, func(d *webhook.Delivery) {
		d.Attempts, d.LastError = 1, "connection refused"
	})
	id4 := e.seedWebhookDelivery("alerts", event.TaskUpdated, func(d *webhook.Delivery) {
		d.Attempts, d.LastStatus, d.DeliveredAt = 2, 200, delivered
	})

	want := strings.Join([]string{
		fmt.Sprintf("event %d task.updated -> alerts: delivered at 2026-12-20T14:02:10Z, 2 attempts", id4),
		fmt.Sprintf("event %d task.deleted -> alerts: failed after 1 attempt: connection refused", id3),
		fmt.Sprintf("event %d task.updated -> audit: failed after 3 attempts, HTTP 500: webhook audit: HTTP 500: boom", id2),
		fmt.Sprintf("event %d task.created -> alerts: delivered at 2026-12-20T14:02:10Z, 1 attempt", id1),
	}, "\n") + "\n"
	if out := e.mustRun("webhook", "deliveries"); out != want {
		t.Errorf("output:\n%s\nwant:\n%s", out, want)
	}

	out := e.mustRun("webhook", "deliveries", "--failed")
	if strings.Contains(out, "delivered at") || strings.Count(out, "\n") != 2 {
		t.Errorf("--failed output:\n%s", out)
	}
	out = e.mustRun("webhook", "deliveries", "alerts", "--limit", "2")
	if strings.Count(out, "\n") != 2 || strings.Contains(out, "-> audit") {
		t.Errorf("alerts --limit 2 output:\n%s", out)
	}
	if out := e.mustRun("webhook", "deliveries", "audit", "--failed", "--limit", "1"); strings.Count(out, "\n") != 1 {
		t.Errorf("audit output:\n%s", out)
	}
	if out := e.mustRun("webhook", "deliveries", "audit", "--limit", "1"); strings.Count(out, "\n") != 1 {
		t.Errorf("audit output:\n%s", out)
	}
	if _, err := e.run("webhook", "deliveries", "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown webhook error = %v, want ErrNotFound", err)
	}

	var views []service.WebhookDeliveryView
	e.mustJSON(&views, "webhook", "deliveries")
	if len(views) != 4 {
		t.Fatalf("json = %+v", views)
	}
	if v := views[2]; v.Webhook != "audit" || v.EventID != id2 || v.EventType != "task.updated" || v.Attempts != 3 ||
		v.LastStatus != 500 || v.Delivered || v.DeliveredAt != "" || v.UpdatedAt != "2026-12-20T14:02:10Z" {
		t.Errorf("json view = %+v", v)
	}
	if v := views[3]; !v.Delivered || v.DeliveredAt != "2026-12-20T14:02:10Z" {
		t.Errorf("json delivered view = %+v", v)
	}
	var failed []service.WebhookDeliveryView
	e.mustJSON(&failed, "webhook", "deliveries", "--failed")
	if len(failed) != 2 {
		t.Errorf("json --failed = %+v", failed)
	}
}

type pingReceiver struct {
	mu       sync.Mutex
	requests int
	header   http.Header
	body     []byte
}

func newPingReceiver(t *testing.T, status int, reply string) (*httptest.Server, *pingReceiver) {
	t.Helper()
	r := &pingReceiver{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.requests++
		r.header, r.body = req.Header.Clone(), body
		r.mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, r
}

func TestWebhookTestSendsPing(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.rt.Environ = []string{"PING_SECRET=s3cret"}
	srv, got := newPingReceiver(t, http.StatusNoContent, "")
	e.mustRun("webhook", "add", "alerts", srv.URL, "--secret-env", "PING_SECRET", "--event", "task.created")

	if out := e.mustRun("webhook", "test", "alerts"); out != "ok: HTTP 204\n" {
		t.Errorf("output = %q", out)
	}
	got.mu.Lock()
	requests, h, body := got.requests, got.header, got.body
	got.mu.Unlock()
	if requests != 1 {
		t.Fatalf("%d requests, want 1", requests)
	}
	if h.Get("X-Ralph-Event") != "webhook.ping" || !strings.HasPrefix(h.Get("X-Ralph-Delivery"), "ping-") {
		t.Errorf("headers = %v", h)
	}
	if want := webhook.Sign([]byte("s3cret"), h.Get("X-Ralph-Timestamp"), body); h.Get("X-Ralph-Signature") != want {
		t.Errorf("signature = %q, want %q", h.Get("X-Ralph-Signature"), want)
	}
	var ev event.Event
	if err := json.Unmarshal(body, &ev); err != nil {
		t.Fatal(err)
	}
	var payload struct{ Message string }
	if err := json.Unmarshal(ev.Payload, &payload); err != nil || payload.Message != "ping from ralph" || ev.ID != 0 || ev.Type != "webhook.ping" || ev.Kind != "" || ev.ProjectID == 0 {
		t.Errorf("event = %+v, payload %+v, err %v", ev, payload, err)
	}
	if n := e.ledgerSize(); n != 0 {
		t.Errorf("ledger has %d rows after a test, want 0", n)
	}

	var res struct {
		Webhook string `json:"webhook"`
		OK      bool   `json:"ok"`
		Status  int    `json:"status"`
		Error   string `json:"error"`
	}
	e.mustJSON(&res, "webhook", "test", "alerts")
	if res.Webhook != "alerts" || !res.OK || res.Status != 204 || res.Error != "" {
		t.Errorf("json = %+v", res)
	}
}

func TestWebhookTestWorksWhenDisabled(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.rt.Environ = []string{"PING_SECRET=s3cret"}
	srv, got := newPingReceiver(t, http.StatusOK, "")
	e.mustRun("webhook", "add", "alerts", srv.URL, "--secret-env", "PING_SECRET")
	e.mustRun("webhook", "disable", "alerts")

	if out := e.mustRun("webhook", "test", "alerts"); out != "ok: HTTP 200\n" {
		t.Errorf("output = %q", out)
	}
	got.mu.Lock()
	defer got.mu.Unlock()
	if got.requests != 1 {
		t.Errorf("%d requests, want 1", got.requests)
	}
}

func TestWebhookTestFailure(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.rt.Environ = []string{"PING_SECRET=s3cret"}
	srv, _ := newPingReceiver(t, http.StatusInternalServerError, "boom")
	e.mustRun("webhook", "add", "alerts", srv.URL, "--secret-env", "PING_SECRET")

	out, err := e.run("webhook", "test", "alerts")
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("error = %v, want one naming HTTP 500", err)
	}
	for _, sentinel := range []error{errs.ErrInterrupted, errs.ErrNotImplemented, errs.ErrNeedsHuman} {
		if errors.Is(err, sentinel) {
			t.Errorf("error wraps %v, which changes the exit code from 1", sentinel)
		}
	}
	if strings.Contains(out, "ok:") {
		t.Errorf("output = %q", out)
	}

	var res struct {
		OK     bool   `json:"ok"`
		Status int    `json:"status"`
		Error  string `json:"error"`
	}
	jsonOut, err := e.run("webhook", "test", "alerts", "--json")
	if err == nil {
		t.Error("--json failure returned no error")
	}
	if jerr := json.Unmarshal([]byte(jsonOut), &res); jerr != nil || res.OK || res.Status != 500 || !strings.Contains(res.Error, "HTTP 500") {
		t.Errorf("json = %q (%+v, %v)", jsonOut, res, jerr)
	}
}

func TestWebhookTestMissingSecret(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	srv, got := newPingReceiver(t, http.StatusOK, "")
	e.mustRun("webhook", "add", "alerts", srv.URL, "--secret-env", "PING_SECRET")

	if _, err := e.run("webhook", "test", "alerts"); err == nil || !strings.Contains(err.Error(), "PING_SECRET") {
		t.Errorf("unset error = %v, want one naming PING_SECRET", err)
	}
	e.rt.Environ = []string{"PING_SECRET="}
	if _, err := e.run("webhook", "test", "alerts"); err == nil || !strings.Contains(err.Error(), "PING_SECRET") {
		t.Errorf("empty error = %v, want one naming PING_SECRET", err)
	}
	got.mu.Lock()
	defer got.mu.Unlock()
	if got.requests != 0 {
		t.Errorf("%d requests made without a secret", got.requests)
	}
}

func TestWebhookTestUnknownName(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	if _, err := e.run("webhook", "test", "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("error = %v, want ErrNotFound", err)
	}
}
