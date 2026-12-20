package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/service"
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
	if !strings.Contains(out, "alerts") || !strings.Contains(strings.Join(row, " "), "https://example.com/hook all yes ALERT_SECRET") {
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
