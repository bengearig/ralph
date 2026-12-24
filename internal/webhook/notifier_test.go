package webhook_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/store/sqlite"
	"github.com/bengearig/ralph/internal/webhook"
)

var _ notifier.Notifier = (*webhook.Notifier)(nil)

var t0 = time.Date(2031, 1, 2, 3, 4, 5, 0, time.UTC)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type world struct {
	st      *sqlite.Store
	project int64
	clock   *clock
	env     map[string]string
	n       *webhook.Notifier
}

func newWorld(t *testing.T) *world {
	t.Helper()
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "ralph.db"), sqlite.WithoutSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p := domain.Project{Slug: "p", Name: "P"}
	if err := st.CreateProject(t.Context(), &p); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	w := &world{st: st, project: p.ID, clock: &clock{t: t0}, env: map[string]string{"SECRET": "s3cret"}}
	sender := webhook.NewSender()
	sender.Now = w.clock.Now
	w.n, err = webhook.New(webhook.Notifier{
		Store: st, ProjectID: p.ID, Sender: sender, Now: w.clock.Now,
		Env: func(name string) (string, bool) { v, ok := w.env[name]; return v, ok },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return w
}

func (w *world) subscribe(t *testing.T, name, url string, active bool, types ...event.Type) webhook.Subscription {
	t.Helper()
	s := webhook.Subscription{ProjectID: w.project, Name: name, URL: url, SecretEnv: "SECRET", EventTypes: types, Active: true}
	if err := w.st.CreateWebhook(t.Context(), &s); err != nil {
		t.Fatalf("CreateWebhook %s: %v", name, err)
	}
	if !active {
		if err := w.st.SetWebhookActive(t.Context(), s.ID, false); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func (w *world) event(t *testing.T, typ event.Type) event.Event {
	t.Helper()
	e := event.Event{
		ProjectID: w.project, Type: typ, Version: event.Version(typ), Kind: typ.Kind(),
		ResourceID: 1, Payload: json.RawMessage(`{"resource":{"id":1}}`),
	}
	if err := w.st.AppendEvent(t.Context(), &e); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	return e
}

func (w *world) ledger(t *testing.T, eventID int64) map[string]webhook.Delivery {
	t.Helper()
	ds, err := w.st.ListWebhookDeliveries(t.Context(), w.project, webhook.DeliveryFilter{})
	if err != nil {
		t.Fatalf("ListWebhookDeliveries: %v", err)
	}
	out := map[string]webhook.Delivery{}
	for _, d := range ds {
		if d.EventID == eventID {
			out[d.SubscriptionName] = d
		}
	}
	return out
}

type receiver struct {
	*httptest.Server
	calls atomic.Int32
}

// newReceiver answers with statuses in turn, then with the last one.
func newReceiver(t *testing.T, statuses ...int) *receiver {
	t.Helper()
	r := &receiver{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		i := int(r.calls.Add(1)) - 1
		rw.WriteHeader(statuses[min(i, len(statuses)-1)])
	}))
	t.Cleanup(r.Close)
	return r
}

func TestNotifyDeliversToMatchingActiveSubscriptions(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	match, other, all, off := newReceiver(t, 200), newReceiver(t, 200), newReceiver(t, 200), newReceiver(t, 200)
	w.subscribe(t, "a-match", match.URL, true, event.TaskCreated)
	w.subscribe(t, "b-other", other.URL, true, event.TaskDeleted)
	w.subscribe(t, "c-all", all.URL, true)
	w.subscribe(t, "d-off", off.URL, false)
	e := w.event(t, event.TaskCreated)

	if err := w.n.Notify(t.Context(), e); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	for name, tc := range map[string]struct {
		r    *receiver
		want int32
	}{"match": {match, 1}, "other": {other, 0}, "all": {all, 1}, "off": {off, 0}} {
		if got := tc.r.calls.Load(); got != tc.want {
			t.Errorf("%s calls = %d, want %d", name, got, tc.want)
		}
	}
	got := w.ledger(t, e.ID)
	if len(got) != 2 {
		t.Fatalf("ledger = %+v, want two rows", got)
	}
	for _, name := range []string{"a-match", "c-all"} {
		d := got[name]
		if d.Attempts != 1 || d.DeliveredAt.IsZero() || d.LastStatus != 200 || d.LastError != "" {
			t.Errorf("%s row = %+v, want delivered once", name, d)
		}
	}
}

func TestNotifyWithNoSubscriptionsIsNil(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if err := w.n.Notify(t.Context(), w.event(t, event.TaskCreated)); err != nil {
		t.Fatalf("Notify: %v", err)
	}
}

func TestFailureRecordsAttemptAndReturnsError(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := newReceiver(t, 500)
	w.subscribe(t, "alerts", r.URL, true)
	e := w.event(t, event.TaskCreated)

	err := w.n.Notify(t.Context(), e)
	if err == nil || err.Error() != "webhooks failed: alerts (HTTP 500)" {
		t.Fatalf("Notify = %v, want webhooks failed: alerts (HTTP 500)", err)
	}
	d := w.ledger(t, e.ID)["alerts"]
	if d.Attempts != 1 || d.LastStatus != 500 || !strings.Contains(d.LastError, "HTTP 500") || !d.DeliveredAt.IsZero() {
		t.Errorf("row = %+v, want one failed attempt with status 500", d)
	}
	if !d.UpdatedAt.Equal(t0) {
		t.Errorf("UpdatedAt = %v, want %v", d.UpdatedAt, t0)
	}
}

func TestAnErrorBodyIsKeptAsText(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(500)
		_, _ = rw.Write([]byte("nul\x00byte\xff"))
	}))
	t.Cleanup(srv.Close)
	w.subscribe(t, "alerts", srv.URL, true)
	e := w.event(t, event.TaskCreated)

	if err := w.n.Notify(t.Context(), e); err == nil {
		t.Fatal("Notify = nil, want an error")
	}
	if got, want := w.ledger(t, e.ID)["alerts"].LastError, "webhook alerts: HTTP 500: nulbyte\uFFFD"; got != want {
		t.Errorf("LastError = %q, want %q", got, want)
	}
}

func TestRetryResendsOnlyToFailedSubscriptions(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	a, b := newReceiver(t, 200), newReceiver(t, 500, 200)
	w.subscribe(t, "a", a.URL, true)
	w.subscribe(t, "b", b.URL, true)
	e := w.event(t, event.TaskCreated)

	err := w.n.Notify(t.Context(), e)
	if err == nil || err.Error() != "webhooks failed: b (HTTP 500)" {
		t.Fatalf("first Notify = %v, want only b failed", err)
	}
	if err := w.n.Notify(t.Context(), e); err != nil {
		t.Fatalf("second Notify: %v", err)
	}
	if a.calls.Load() != 1 || b.calls.Load() != 2 {
		t.Errorf("calls a=%d b=%d, want 1 and 2", a.calls.Load(), b.calls.Load())
	}
	got := w.ledger(t, e.ID)
	if d := got["a"]; d.Attempts != 1 || d.DeliveredAt.IsZero() {
		t.Errorf("a row = %+v", d)
	}
	if d := got["b"]; d.Attempts != 2 || d.DeliveredAt.IsZero() || d.LastError != "" {
		t.Errorf("b row = %+v", d)
	}
	if err := w.n.Notify(t.Context(), e); err != nil {
		t.Fatalf("third Notify: %v", err)
	}
	if a.calls.Load() != 1 || b.calls.Load() != 2 {
		t.Errorf("third call sent: a=%d b=%d", a.calls.Load(), b.calls.Load())
	}
}

func TestMissingSecretIsAFailureWithoutRequest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := newReceiver(t, 200)
	w.subscribe(t, "alerts", r.URL, true)
	delete(w.env, "SECRET")
	e := w.event(t, event.TaskCreated)

	err := w.n.Notify(t.Context(), e)
	if err == nil || err.Error() != "webhooks failed: alerts (environment variable SECRET is not set)" {
		t.Fatalf("Notify = %v", err)
	}
	if r.calls.Load() != 0 {
		t.Errorf("calls = %d, want none", r.calls.Load())
	}
	d := w.ledger(t, e.ID)["alerts"]
	if d.Attempts != 1 || d.LastError != "environment variable SECRET is not set" || !d.DeliveredAt.IsZero() {
		t.Errorf("row = %+v", d)
	}
}

func TestEmptySecretValueIsAFailure(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := newReceiver(t, 200)
	w.subscribe(t, "alerts", r.URL, true)
	w.env["SECRET"] = ""
	e := w.event(t, event.TaskCreated)

	err := w.n.Notify(t.Context(), e)
	if err == nil || !strings.Contains(err.Error(), "environment variable SECRET is not set") {
		t.Fatalf("Notify = %v", err)
	}
	if r.calls.Load() != 0 {
		t.Errorf("calls = %d, want none", r.calls.Load())
	}
}

func TestNetworkErrorIsNamedInTheError(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	r := newReceiver(t, 200)
	w.subscribe(t, "alerts", r.URL, true)
	r.Close()
	err := w.n.Notify(t.Context(), w.event(t, event.TaskCreated))
	if err == nil || !strings.HasPrefix(err.Error(), "webhooks failed: alerts (") || strings.Contains(err.Error(), "HTTP") {
		t.Fatalf("Notify = %v, want a network failure of alerts", err)
	}
}

func TestSubscriptionChangesApplyToNextEvent(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	first, second := newReceiver(t, 200), newReceiver(t, 200)
	s1 := w.subscribe(t, "first", first.URL, true)
	if err := w.n.Notify(t.Context(), w.event(t, event.TaskCreated)); err != nil {
		t.Fatal(err)
	}
	w.subscribe(t, "second", second.URL, true)
	if err := w.st.SetWebhookActive(t.Context(), s1.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := w.n.Notify(t.Context(), w.event(t, event.TaskCreated)); err != nil {
		t.Fatal(err)
	}
	if first.calls.Load() != 1 || second.calls.Load() != 1 {
		t.Errorf("calls first=%d second=%d, want 1 and 1", first.calls.Load(), second.calls.Load())
	}
}

func TestNewRefusesBadOptions(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	good := webhook.Notifier{
		Store: w.st, ProjectID: w.project, Sender: webhook.NewSender(),
		Env: func(string) (string, bool) { return "", false },
	}
	tests := []struct {
		name   string
		mutate func(*webhook.Notifier)
	}{
		{"nil store", func(n *webhook.Notifier) { n.Store = nil }},
		{"zero project", func(n *webhook.Notifier) { n.ProjectID = 0 }},
		{"nil sender", func(n *webhook.Notifier) { n.Sender = nil }},
		{"nil env", func(n *webhook.Notifier) { n.Env = nil }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			o := good
			tt.mutate(&o)
			if _, err := webhook.New(o); !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("New = %v, want ErrInvalid", err)
			}
		})
	}
	n, err := webhook.New(good)
	if err != nil {
		t.Fatal(err)
	}
	if n.Now == nil || n.Now().Location() != time.UTC {
		t.Error("Now is not defaulted to UTC")
	}
	if n.Name() != "webhooks" || n.Types() != nil {
		t.Errorf("Name = %q, Types = %v", n.Name(), n.Types())
	}
}

func TestEndToEndThroughProcessor(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var (
		mu      sync.Mutex
		calls   int
		sigOK   bool
		deliver string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls == 1 {
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		ts := r.Header.Get("X-Ralph-Timestamp")
		sigOK = r.Header.Get("X-Ralph-Signature") == webhook.Sign([]byte("s3cret"), ts, body)
		deliver = r.Header.Get("X-Ralph-Delivery")
	}))
	t.Cleanup(srv.Close)
	sub := w.subscribe(t, "alerts", srv.URL, true)

	hs, err := notifier.Handlers([]notifier.Notifier{w.n})
	if err != nil {
		t.Fatal(err)
	}
	p, err := processor.New(processor.Options{Store: w.st, ProjectID: w.project, Handlers: hs, Clock: w.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	pass := func() processor.Result {
		t.Helper()
		r, err := p.Once(t.Context(), processor.PassOptions{})
		if err != nil {
			t.Fatalf("Once: %v", err)
		}
		return r
	}
	pass()
	e := w.event(t, event.TaskCreated)
	if r := pass(); r.Failed != 1 || r.Delivered != 0 {
		t.Fatalf("first delivery pass = %+v, want one failure", r)
	}
	if r := pass(); r.Delivered != 0 {
		t.Fatalf("pass before backoff = %+v, want nothing delivered", r)
	}
	w.clock.Advance(30 * time.Second)
	if r := pass(); r.Delivered != 1 || r.Failed != 0 {
		t.Fatalf("retry pass = %+v, want one delivered", r)
	}

	mu.Lock()
	defer mu.Unlock()
	if calls != 2 || !sigOK || deliver != webhook.DeliveryID(e.ID, sub.ID) {
		t.Errorf("calls=%d signature ok=%v delivery=%q", calls, sigOK, deliver)
	}
	if d := w.ledger(t, e.ID)["alerts"]; d.Attempts != 2 || d.DeliveredAt.IsZero() {
		t.Errorf("ledger row = %+v, want attempts 2 delivered", d)
	}
	counts, err := w.st.CountDeliveries(t.Context(), w.project)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Queued != 0 || counts.Failed != 0 {
		t.Errorf("counts = %+v, want no undelivered", counts)
	}
}
