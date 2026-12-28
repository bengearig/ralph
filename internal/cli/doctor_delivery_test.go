package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/webhook"
)

// deliveryEnv is a healthy project that embeds through an Ollama server, which
// stays healthy to doctor's model check while the embed server is down.
func deliveryEnv(t *testing.T) (*planEnv, string, *embedServer, func(processor string)) {
	t.Helper()
	embedder := newEmbedServer(t)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			_, _ = w.Write([]byte(`{"models":[{"name":"tiny:latest"}]}`))
			return
		}
		embedder.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	e, db := doctorProject(t)
	configure := func(processor string) {
		setConfig(t, e, "embeddings:\n  ollama:\n    base_url: "+front.URL+"\n    model: tiny\nprocessor:\n"+processor)
	}
	configure("  auto: false\n")
	e.rt.Environ = append(e.rt.Environ, config.EnvVar("embeddings.provider")+"=ollama")
	return e, db, embedder, configure
}

type queues struct {
	deliveries  event.DeliveryCounts
	index       int
	mark        int64
	undelivered []event.Delivery
}

func (e *planEnv) queues() queues {
	e.t.Helper()
	ctx := context.Background()
	a, err := openApp(ctx, e.rt, globalFlags(e.t, e.rt))
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	st, pid := a.local.st, a.local.project.Project.ID
	var q queues
	if q.deliveries, err = st.CountDeliveries(ctx, pid); err != nil {
		e.t.Fatal(err)
	}
	if q.index, err = st.CountIndexQueue(ctx, pid); err != nil {
		e.t.Fatal(err)
	}
	if q.mark, _, err = st.ConsumerMark(ctx, pid, webhook.NotifierName); err != nil {
		e.t.Fatal(err)
	}
	if q.undelivered, err = st.ListDeliveries(ctx, pid, event.DeliveryFilter{}); err != nil {
		e.t.Fatal(err)
	}
	return q
}

func TestDoctorIdleDelivery(t *testing.T) {
	t.Parallel()
	e, _, _, configure := deliveryEnv(t)
	idle := map[string]expected{
		"delivery.deliveries": want(doctorOK, "0 queued"),
		"delivery.index":      want(doctorOK, "0 queued"),
		"delivery.events":     want(doctorOK, "0 event(s) not dispatched yet"),
	}
	doctorExpect(e, idle)
	configure("  auto: true\n")
	doctorExpect(e, idle)
}

func TestDoctorFailedDeliveryAndIndexItem(t *testing.T) {
	t.Parallel()
	e, _, embedder, _ := deliveryEnv(t)
	// The first pass marks the consumer, so that later events reach it.
	e.mustRun("process", "--once")
	e.mustRun("webhook", "add", "alerts", "https://hooks.example.test/x", "--secret-env", "UNSET_SECRET")
	embedder.down.Store(true)
	e.mustRun("doc", "create", "Migrations", "--kind", "note", "--body", "how the sqlite migrations run")
	e.mustRun("doc", "create", "Weather", "--kind", "note", "--body", "rain and sun")
	e.mustRun("process", "--once")

	const fix = `run "ralph process --once --retry-now"`
	doctorExpect(e, map[string]expected{
		"delivery.deliveries": want(doctorWarning, "2 queued, 2 failed; newest failure, consumer webhooks: ",
			"alerts (environment variable UNSET_SECRET is not set)", fix),
		"delivery.index":  want(doctorWarning, "2 queued, 2 failed; newest failure, D-2: ", "503", fix),
		"delivery.events": want(doctorOK, "0 event(s)"),
	})
	if _, code := doctorRun(e); code != 0 {
		t.Errorf("exit %d, want 0: failed queued work is a warning", code)
	}
}

func TestDoctorUndispatchedEvents(t *testing.T) {
	t.Parallel()
	e, db, _, configure := deliveryEnv(t)
	events := func(w expected) {
		t.Helper()
		doctorExpect(e, map[string]expected{"delivery.events": w})
	}
	e.mustRun("doc", "create", "Before", "--kind", "note", "--body", "recorded before any pass")
	events(want(doctorOK, "0 event(s)"))

	e.mustRun("process", "--once")
	e.mustRun("doc", "create", "After", "--kind", "note", "--body", "recorded after the pass")
	events(want(doctorWarning, "1 event(s) not dispatched yet", `run "ralph process --once"`))
	configure("  auto: true\n")
	events(want(doctorOK, "1 event(s) not dispatched yet"))
	configure("  auto: false\n")

	execSQL(t, db, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1000)
		INSERT INTO events (project_id, type, version, kind, resource_id, payload, created_at)
		SELECT e.project_id, e.type, e.version, e.kind, e.resource_id, e.payload, e.created_at
		FROM n, (SELECT * FROM events ORDER BY id LIMIT 1) e`)
	events(want(doctorWarning, "1000 or more event(s) not dispatched yet"))
}

func TestDoctorRunsNoProcessor(t *testing.T) {
	t.Parallel()
	e, _, embedder, configure := deliveryEnv(t)
	var received atomic.Int64
	receiver := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { received.Add(1) }))
	t.Cleanup(receiver.Close)
	e.mustRun("process", "--once")
	e.mustRun("webhook", "add", "alerts", receiver.URL, "--secret-env", "ALERT_SECRET")
	e.rt.Environ = append(e.rt.Environ, "ALERT_SECRET=s3cret")
	e.mustRun("doc", "create", "Migrations", "--kind", "note", "--body", "how the sqlite migrations run")
	configure("  auto: true\n")

	before, requests := e.queues(), embedder.requests.Load()
	if before.index != 1 {
		t.Fatalf("queues = %+v, want the written owner queued", before)
	}
	doctorExpect(e, map[string]expected{
		"delivery.index":  want(doctorOK, "1 queued"),
		"delivery.events": want(doctorOK, "1 event(s)"),
	})
	if after := e.queues(); !reflect.DeepEqual(after, before) {
		t.Errorf("queues = %+v, want %+v", after, before)
	}
	if got := embedder.requests.Load(); got != requests || received.Load() != 0 {
		t.Errorf("embed requests %d to %d, %d webhook request(s), want none", requests, got, received.Load())
	}

	// The same pass that doctor leaves out does this work.
	e.mustRun("process", "--once")
	if got := e.queues(); got.index != 0 || got.mark == before.mark || received.Load() != 1 {
		t.Errorf("after a pass: queues %+v, %d webhook request(s)", got, received.Load())
	}
}
