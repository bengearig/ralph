package cli

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/appservice"
	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
)

// seedDeliveries gives a project a webhook to url and an event for each title,
// which the first pass claims together.
func (h *hosted) seedDeliveries(slug, url string, titles ...string) (store.Store, domain.Project) {
	h.t.Helper()
	h.project(slug)
	st := h.open()
	p, err := st.GetProjectBySlug(h.t.Context(), slug)
	if err != nil {
		h.t.Fatal(err)
	}
	loaded, err := config.Load(config.Sources{Environ: h.rt.Environ})
	if err != nil {
		h.t.Fatal(err)
	}
	svc, err := appservice.NewFactory(st, loaded.Config, nil).Service(p.ID, domain.Principal{})
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := svc.AddWebhook(h.t.Context(), service.AddWebhookInput{
		Name: "hook", URL: url, SecretEnv: "HOOK_SECRET", EventTypes: []string{"initiative.created"},
	}); err != nil {
		h.t.Fatal(err)
	}
	if err := st.SetConsumerMark(h.t.Context(), p.ID, webhook.NotifierName, 0); err != nil {
		h.t.Fatal(err)
	}
	for _, title := range titles {
		if _, err := svc.CreateInitiative(h.t.Context(), service.InitiativeInput{Title: title}); err != nil {
			h.t.Fatal(err)
		}
	}
	return st, p
}

// wantNeverAttempted checks that n deliveries are queued, unclaimed and untried.
func wantNeverAttempted(t *testing.T, st store.Store, project int64, n int) {
	t.Helper()
	ds, err := st.ListDeliveries(t.Context(), project, event.DeliveryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != n {
		t.Fatalf("%d deliveries queued, want %d", len(ds), n)
	}
	for _, d := range ds {
		if d.Attempts != 0 || d.LastError != "" || !d.ClaimedUntil.IsZero() {
			t.Errorf("delivery of event %d = %+v, want it never attempted", d.EventID, d)
		}
	}
}

func TestServeWithoutAProcessorLeavesWorkQueued(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		environ, args []string
	}{
		"setting": {environ: []string{"RALPH_SERVER__PROCESSOR=false"}},
		"flag":    {args: []string{"--no-processor"}},
		"flag over setting": {
			environ: []string{"RALPH_SERVER__PROCESSOR=true"}, args: []string{"--no-processor"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHosted(t)
			receiver := newHookReceiver(t, nil)
			st, p := h.seedDeliveries("alpha", receiver.URL, "before")
			events, err := st.ListEvents(t.Context(), p.ID, event.Filter{})
			if err != nil || len(events) == 0 {
				t.Fatalf("events = %v, %v", events, err)
			}
			last := events[len(events)-1].ID
			if err := st.CreateDeliveries(t.Context(), []event.Delivery{{EventID: last, Consumer: webhook.NotifierName}}); err != nil {
				t.Fatal(err)
			}
			if err := st.SetConsumerMark(t.Context(), p.ID, webhook.NotifierName, last); err != nil {
				t.Fatal(err)
			}
			// Created while off; its events must not be taken for history later.
			h.project("beta")

			rt, _, _ := testRuntime(t)
			rt.Environ = append([]string{"RALPH_EMBEDDINGS__PROVIDER=none", "HOOK_SECRET=s3cret", "RALPH_PROCESSOR__INTERVAL=10ms"}, tc.environ...)
			h.serve = startServe(t, rt, nil, append([]string{"--db", h.db}, tc.args...)...)
			h.awaitLog("event processing is off")
			h.webhook("beta", "hook", receiver.URL)
			h.initiative("beta", "while off")
			h.initiative("alpha", "also while off")
			// Many intervals, in which a running processor would have delivered.
			select {
			case c := <-receiver.calls:
				t.Fatalf("delivered %+v with processing off", c)
			case <-time.After(200 * time.Millisecond):
			}
			h.stop()
			wantNeverAttempted(t, st, p.ID, 1)
			if mark, _, err := st.ConsumerMark(t.Context(), p.ID, webhook.NotifierName); err != nil || mark != last {
				t.Errorf("mark = %d, %v; want %d, nothing dispatched", mark, err, last)
			}

			h.start(nil)
			got := map[string]bool{}
			for range 3 {
				got[receiver.next(t).Title] = true
			}
			for _, title := range []string{"before", "also while off", "while off"} {
				if !got[title] {
					t.Errorf("delivered %v, want %q", got, title)
				}
			}
			h.awaitDelivered("alpha", "beta")
			h.stop()
		})
	}
}

// holdingReceiver holds the call for the event titled "held" until the gate
// opens or the sender gives up.
func holdingReceiver(t *testing.T) (*hookReceiver, *gate) {
	t.Helper()
	g := newGate()
	t.Cleanup(g.open)
	return newHookReceiver(t, func(r *http.Request, c hookCall) int {
		if c.Title == "held" {
			g.hold(r.Context())
		}
		return http.StatusOK
	}), g
}

func TestServeFinishesTheDeliveryInHandOnShutdown(t *testing.T) {
	t.Parallel()
	h := newHosted(t)
	receiver, held := holdingReceiver(t)
	st, p := h.seedDeliveries("alpha", receiver.URL, "held", "next")
	h.start(nil)
	held.awaitEntry(t)
	h.serve.cancel()
	select {
	case <-h.serve.done:
		t.Fatalf("serve returned with a delivery in hand: %v", h.serve.err)
	case <-time.After(50 * time.Millisecond):
	}
	held.open()
	if err := h.serve.wait(); err != nil {
		t.Errorf("err = %v, want nil", err)
	}

	if got := receiver.next(t); got.Title != "held" || len(receiver.calls) != 0 {
		t.Errorf("got %+v and %d more, want only the delivery in hand", got, len(receiver.calls))
	}
	wantNeverAttempted(t, st, p.ID, 1)

	h.start(nil)
	if got := receiver.next(t); got.Title != "next" {
		t.Errorf("after the restart got %+v", got)
	}
	h.awaitDelivered("alpha")
	h.stop()
}

func TestServeCutsOffADeliveryAfterShutdownTimeout(t *testing.T) {
	t.Parallel()
	h := newHosted(t)
	receiver, held := holdingReceiver(t)
	st, p := h.seedDeliveries("alpha", receiver.URL, "held", "next")
	h.start(nil, "RALPH_SERVER__SHUTDOWN_TIMEOUT=10ms")
	held.awaitEntry(t)

	err := h.serve.stop()
	assertExitOne(t, err)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "processing still running after server.shutdown_timeout") {
		t.Errorf("err = %v, want processing cut off", err)
	}
	wantNeverAttempted(t, st, p.ID, 2)

	held.open()
	receiver.next(t)
	h.start(nil)
	for _, want := range []string{"held", "next"} {
		if got := receiver.next(t); got.Title != want {
			t.Errorf("after the restart got %+v, want %q", got, want)
		}
	}
	h.awaitDelivered("alpha")
	h.stop()
}

// stubbornNotifier ignores cancellation until it is released.
type stubbornNotifier struct{ entered, cancelled, released chan struct{} }

func (stubbornNotifier) Name() string        { return "stubborn" }
func (stubbornNotifier) Types() []event.Type { return []event.Type{event.InitiativeCreated} }
func (n stubbornNotifier) Notify(ctx context.Context, _ event.Event) error {
	close(n.entered)
	<-ctx.Done()
	close(n.cancelled)
	<-n.released
	return nil
}

func TestServeKeepsTheStoreOpenUntilTheProcessorReturns(t *testing.T) {
	t.Parallel()
	h := newHosted(t)
	receiver := newHookReceiver(t, nil)
	st, p := h.seedDeliveries("alpha", receiver.URL, "one")
	if err := st.SetConsumerMark(t.Context(), p.ID, "stubborn", 0); err != nil {
		t.Fatal(err)
	}
	n := stubbornNotifier{make(chan struct{}), make(chan struct{}), make(chan struct{})}
	release := func() {
		select {
		case <-n.released:
		default:
			close(n.released)
		}
	}
	h.start(func(b *builder) { b.notifiers = []notifier.Notifier{n} }, "RALPH_SERVER__SHUTDOWN_TIMEOUT=10ms")
	t.Cleanup(release)
	await := func(c chan struct{}, what string) {
		t.Helper()
		select {
		case <-c:
		case <-time.After(waitLimit):
			t.Fatal(what)
		}
	}
	await(n.entered, "the notifier was not called")
	h.serve.cancel()
	await(n.cancelled, "the delivery was not cut off")
	select {
	case <-h.serve.done:
		t.Fatalf("serve returned with the processor running: %v", h.serve.err)
	case <-time.After(50 * time.Millisecond):
	}

	release()
	if err := h.serve.wait(); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the shutdown timeout", err)
	}
	// Recorded after the cut, so the store was still open.
	if got, err := st.CountDeliveries(t.Context(), p.ID); err != nil || got.Queued != 0 {
		t.Errorf("deliveries = %+v, %v; want none queued", got, err)
	}
}
