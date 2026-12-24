package processor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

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

type fakeHandler struct {
	name  string
	types []event.Type
	fn    func(context.Context, event.Event) error

	mu   sync.Mutex
	seen []int64
}

func (h *fakeHandler) Name() string        { return h.name }
func (h *fakeHandler) Types() []event.Type { return h.types }

func (h *fakeHandler) Handle(ctx context.Context, e event.Event) error {
	h.mu.Lock()
	h.seen = append(h.seen, e.ID)
	h.mu.Unlock()
	if h.fn != nil {
		return h.fn(ctx, e)
	}
	return nil
}

func (h *fakeHandler) Seen() []int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]int64(nil), h.seen...)
}

type world struct {
	st      *sqlite.Store
	db      *sql.DB
	project int64
	clock   *clock
}

func newWorld(t *testing.T) *world {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ralph.db")
	st, err := sqlite.Open(t.Context(), path, sqlite.WithoutSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	p := domain.Project{Slug: "p", Name: "P"}
	if err := st.CreateProject(t.Context(), &p); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	return &world{st: st, db: db, project: p.ID, clock: &clock{t: t0}}
}

func (w *world) processor(t *testing.T, hs ...Handler) *Processor {
	t.Helper()
	return w.processorWith(t, Options{Handlers: hs})
}

func (w *world) processorWith(t *testing.T, o Options) *Processor {
	t.Helper()
	o.Store, o.ProjectID, o.Clock = w.st, w.project, w.clock.Now
	p, err := New(o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return p
}

func (w *world) append(t *testing.T, typ event.Type) event.Event {
	t.Helper()
	return appendEvent(t.Context(), t, w.st, w.project, typ)
}

func appendEvent(ctx context.Context, t *testing.T, st store.Store, project int64, typ event.Type) event.Event {
	t.Helper()
	e := event.Event{
		ProjectID:  project,
		Type:       typ,
		Version:    event.Version(typ),
		Kind:       typ.Kind(),
		ResourceID: 1,
		Payload:    json.RawMessage(`{"resource":{"id":1}}`),
	}
	if err := st.AppendEvent(ctx, &e); err != nil {
		t.Errorf("AppendEvent: %v", err)
	}
	return e
}

type row struct {
	attempts  int
	lastError string
	next      time.Time
	delivered bool
}

func (w *world) row(t *testing.T, eventID int64, consumer string) row {
	t.Helper()
	var (
		r         row
		next, did string
	)
	err := w.db.QueryRowContext(t.Context(),
		`SELECT attempts, last_error, next_attempt_at, delivered_at FROM event_deliveries WHERE event_id = ? AND consumer = ?`,
		eventID, consumer).Scan(&r.attempts, &r.lastError, &next, &did)
	if err != nil {
		t.Fatalf("delivery of event %d to %s: %v", eventID, consumer, err)
	}
	r.next, err = time.Parse(time.RFC3339Nano, next)
	if err != nil {
		t.Fatal(err)
	}
	r.delivered = did != ""
	return r
}

func (w *world) deliveryCount(t *testing.T, consumer string) int {
	t.Helper()
	var n int
	if err := w.db.QueryRowContext(t.Context(),
		`SELECT count(*) FROM event_deliveries WHERE consumer = ?`, consumer).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func once(t *testing.T, p *Processor, o PassOptions) Result {
	t.Helper()
	r, err := p.Once(t.Context(), o)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	return r
}

func wantIDs(t *testing.T, label string, got []int64, want ...int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", label, got, want)
		}
	}
}

func failing(msg string) func(context.Context, event.Event) error {
	return func(context.Context, event.Event) error { return errors.New(msg) }
}

func TestNewConsumerSkipsHistory(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.append(t, event.TaskCreated)
	w.append(t, event.TaskCreated)
	h := &fakeHandler{name: "h"}
	p := w.processor(t, h)

	if r := once(t, p, PassOptions{}); r != (Result{}) {
		t.Fatalf("first pass = %v, want nothing", r)
	}
	later := w.append(t, event.TaskCreated)
	r := once(t, p, PassOptions{})
	if r != (Result{Dispatched: 1, Delivered: 1}) {
		t.Fatalf("second pass = %v", r)
	}
	wantIDs(t, "seen", h.Seen(), later.ID)
}

func TestDispatchFiltersByType(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	only := &fakeHandler{name: "only", types: []event.Type{event.TaskCreated}}
	all := &fakeHandler{name: "all"}
	p := w.processor(t, only, all)
	once(t, p, PassOptions{})

	a := w.append(t, event.TaskCreated)
	b := w.append(t, event.TaskUpdated)
	c := w.append(t, event.TaskDeleted)
	r := once(t, p, PassOptions{})
	if r != (Result{Dispatched: 4, Delivered: 4}) {
		t.Fatalf("pass = %v", r)
	}
	wantIDs(t, "only", only.Seen(), a.ID)
	wantIDs(t, "all", all.Seen(), a.ID, b.ID, c.ID)

	w.append(t, event.TaskUpdated)
	if r := once(t, p, PassOptions{}); r != (Result{Dispatched: 1, Delivered: 1}) {
		t.Fatalf("pass after unmatched event = %v", r)
	}
	wantIDs(t, "only after", only.Seen(), a.ID)
	if n := w.deliveryCount(t, "only"); n != 1 {
		t.Fatalf("%d deliveries for the filtered handler, want 1", n)
	}
}

func TestDispatchPagesThroughBatches(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	h := &fakeHandler{name: "h"}
	p := w.processorWith(t, Options{Handlers: []Handler{h}, Batch: 2})
	once(t, p, PassOptions{})
	for range 5 {
		w.append(t, event.TaskCreated)
	}
	if r := once(t, p, PassOptions{}); r != (Result{Dispatched: 5, Delivered: 5}) {
		t.Fatalf("pass = %v", r)
	}
}

func TestDeliverSuccess(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	h := &fakeHandler{name: "h"}
	p := w.processor(t, h)
	once(t, p, PassOptions{})
	e := w.append(t, event.TaskCreated)

	r := once(t, p, PassOptions{})
	if r != (Result{Dispatched: 1, Delivered: 1}) {
		t.Fatalf("pass = %v", r)
	}
	if !w.row(t, e.ID, "h").delivered {
		t.Fatal("delivery not completed")
	}
	r = once(t, p, PassOptions{})
	if r != (Result{}) {
		t.Fatalf("second pass = %v, want nothing", r)
	}
	if got := r.String(); got != "0 dispatched, 0 delivered, 0 failed" {
		t.Fatalf("String = %q", got)
	}
	if got := (Result{Dispatched: 1, Delivered: 2, Failed: 3}).String(); got != "1 dispatched, 2 delivered, 3 failed" {
		t.Fatalf("String = %q", got)
	}
}

func TestFailureKeepsDeliveryWithBackoff(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	long := strings.Repeat("x", 3000)
	h := &fakeHandler{name: "h", fn: failing("boom " + long)}
	p := w.processor(t, h)
	once(t, p, PassOptions{})
	e := w.append(t, event.TaskCreated)

	r := once(t, p, PassOptions{})
	if r != (Result{Dispatched: 1, Failed: 1}) {
		t.Fatalf("pass = %v", r)
	}
	got := w.row(t, e.ID, "h")
	if got.delivered || got.attempts != 1 || !got.next.Equal(t0.Add(30*time.Second)) {
		t.Fatalf("row = %+v, want undelivered, attempts 1, next +30s", got)
	}
	if len([]rune(got.lastError)) != 2000 || !strings.HasPrefix(got.lastError, "boom x") {
		t.Fatalf("last error has %d characters: %.20q", len([]rune(got.lastError)), got.lastError)
	}

	if r := once(t, p, PassOptions{}); r != (Result{}) {
		t.Fatalf("early pass = %v, want nothing", r)
	}
	if n := len(h.Seen()); n != 1 {
		t.Fatalf("handler called %d times before the next attempt time, want 1", n)
	}

	w.clock.Advance(30 * time.Second)
	if r := once(t, p, PassOptions{}); r != (Result{Failed: 1}) {
		t.Fatalf("retry = %v", r)
	}
	got = w.row(t, e.ID, "h")
	if got.attempts != 2 || !got.next.Equal(w.clock.Now().Add(60*time.Second)) {
		t.Fatalf("row = %+v, want attempts 2, next +60s", got)
	}

	for range 10 {
		w.clock.Advance(time.Hour)
		once(t, p, PassOptions{})
	}
	got = w.row(t, e.ID, "h")
	if !got.next.Equal(w.clock.Now().Add(time.Hour)) {
		t.Fatalf("next = %v, want one hour after %v", got.next, w.clock.Now())
	}
}

func TestDefaultBackoff(t *testing.T) {
	t.Parallel()
	want := map[int]time.Duration{
		1: 30 * time.Second, 2: time.Minute, 3: 2 * time.Minute, 7: 32 * time.Minute,
		8: time.Hour, 9: time.Hour, 100: time.Hour, 1 << 40: time.Hour,
	}
	for attempts, d := range want {
		if got := DefaultBackoff(attempts); got != d {
			t.Errorf("DefaultBackoff(%d) = %v, want %v", attempts, got, d)
		}
	}
}

func TestRetryNowIgnoresWait(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var fail atomicBool
	fail.Set(true)
	h := &fakeHandler{name: "h", fn: func(context.Context, event.Event) error {
		if fail.Get() {
			return errors.New("not yet")
		}
		return nil
	}}
	p := w.processor(t, h)
	once(t, p, PassOptions{})
	e := w.append(t, event.TaskCreated)
	once(t, p, PassOptions{})

	fail.Set(false)
	if r := once(t, p, PassOptions{}); r != (Result{}) {
		t.Fatalf("plain pass = %v, want nothing", r)
	}
	if r := once(t, p, PassOptions{RetryNow: true}); r != (Result{Delivered: 1}) {
		t.Fatalf("retry-now pass = %v", r)
	}
	if !w.row(t, e.ID, "h").delivered {
		t.Fatal("not delivered")
	}
}

type atomicBool struct {
	mu sync.Mutex
	v  bool
}

func (a *atomicBool) Set(v bool) { a.mu.Lock(); a.v = v; a.mu.Unlock() }
func (a *atomicBool) Get() bool  { a.mu.Lock(); defer a.mu.Unlock(); return a.v }

func TestAStoredFailureIsText(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	p := w.processor(t, &fakeHandler{name: "h", fn: failing("nul\x00byte\xff")})
	once(t, p, PassOptions{})
	e := w.append(t, event.TaskCreated)
	once(t, p, PassOptions{})

	if got, want := w.row(t, e.ID, "h").lastError, "nulbyte\uFFFD"; got != want {
		t.Errorf("last error = %q, want %q", got, want)
	}
}

func TestFailureDoesNotStopThePass(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var bad int64
	h := &fakeHandler{name: "h"}
	h.fn = func(_ context.Context, e event.Event) error {
		if e.ID == bad {
			return errors.New("bad event")
		}
		return nil
	}
	p := w.processor(t, h)
	once(t, p, PassOptions{})
	first := w.append(t, event.TaskCreated)
	bad = first.ID
	w.append(t, event.TaskCreated)

	r, err := p.Once(t.Context(), PassOptions{})
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if r != (Result{Dispatched: 2, Delivered: 1, Failed: 1}) {
		t.Fatalf("pass = %v", r)
	}
}

func TestHandlerPanicIsAFailure(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var bad int64
	h := &fakeHandler{name: "h"}
	h.fn = func(_ context.Context, e event.Event) error {
		if e.ID == bad {
			panic("kaboom")
		}
		return nil
	}
	p := w.processor(t, h)
	once(t, p, PassOptions{})
	first := w.append(t, event.TaskCreated)
	bad = first.ID
	second := w.append(t, event.TaskCreated)

	r := once(t, p, PassOptions{})
	if r != (Result{Dispatched: 2, Delivered: 1, Failed: 1}) {
		t.Fatalf("pass = %v", r)
	}
	got := w.row(t, first.ID, "h")
	if got.delivered || !strings.Contains(got.lastError, "panic") || !strings.Contains(got.lastError, "kaboom") {
		t.Fatalf("row = %+v, want a failure mentioning the panic", got)
	}
	if !w.row(t, second.ID, "h").delivered {
		t.Fatal("the pass did not go on after the panic")
	}
}

func TestTwoProcessorsDoNotDeliverTwice(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var (
		mu    sync.Mutex
		count = map[int64]int{}
	)
	record := func(_ context.Context, e event.Event) error {
		mu.Lock()
		count[e.ID]++
		mu.Unlock()
		return nil
	}
	a := w.processor(t, &fakeHandler{name: "shared", fn: record})
	b := w.processor(t, &fakeHandler{name: "shared", fn: record})
	once(t, a, PassOptions{})
	const n = 20
	for range n {
		w.append(t, event.TaskCreated)
	}

	var wg sync.WaitGroup
	for _, p := range []*Processor{a, b} {
		wg.Go(func() {
			if _, err := p.Once(t.Context(), PassOptions{}); err != nil {
				t.Errorf("Once: %v", err)
			}
		})
	}
	wg.Wait()

	if len(count) != n {
		t.Fatalf("%d events delivered, want %d", len(count), n)
	}
	for id, c := range count {
		if c != 1 {
			t.Errorf("event %d delivered %d times", id, c)
		}
	}
}

func TestExpiredClaimIsTaken(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	h := &fakeHandler{name: "h"}
	p := w.processor(t, h)
	once(t, p, PassOptions{})
	e := w.append(t, event.TaskCreated)
	if _, err := p.dispatch(t.Context(), PassOptions{}, h); err != nil {
		t.Fatal(err)
	}
	claimed, err := w.st.ClaimDeliveries(t.Context(), event.ClaimOptions{
		ProjectID: w.project, Consumers: []string{"h"}, Now: w.clock.Now(), Lease: 5 * time.Minute, Limit: 10,
	})
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim = %v, %v", claimed, err)
	}

	if r := once(t, p, PassOptions{}); r != (Result{}) {
		t.Fatalf("pass during the lease = %v, want nothing", r)
	}
	w.clock.Advance(5*time.Minute + time.Second)
	if r := once(t, p, PassOptions{}); r != (Result{Delivered: 1}) {
		t.Fatalf("pass after the lease = %v", r)
	}
	wantIDs(t, "seen", h.Seen(), e.ID)
}

func TestUnregisteredConsumerIsNotClaimed(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	old := &fakeHandler{name: "old"}
	p := w.processor(t, old)
	once(t, p, PassOptions{})
	e := w.append(t, event.TaskCreated)
	if _, err := p.dispatch(t.Context(), PassOptions{}, old); err != nil {
		t.Fatal(err)
	}

	other := &fakeHandler{name: "other"}
	q := w.processor(t, other)
	if r := once(t, q, PassOptions{RetryNow: true}); r.Delivered != 0 || len(old.Seen()) != 0 {
		t.Fatalf("pass = %v, old saw %v", r, old.Seen())
	}
	if w.row(t, e.ID, "old").delivered {
		t.Fatal("a row of an unregistered consumer was delivered")
	}
}

func TestNoTransactionDuringHandler(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var appended int64
	h := &fakeHandler{name: "h"}
	h.fn = func(ctx context.Context, e event.Event) error {
		if e.ID != appended {
			return nil
		}
		appendEvent(ctx, t, w.st, w.project, event.TaskDeleted)
		return nil
	}
	p := w.processor(t, h)
	once(t, p, PassOptions{})
	appended = w.append(t, event.TaskCreated).ID

	done := make(chan Result, 1)
	go func() {
		r, err := p.Once(t.Context(), PassOptions{})
		if err != nil {
			t.Errorf("Once: %v", err)
		}
		done <- r
	}()
	select {
	case r := <-done:
		if r.Delivered != 1 {
			t.Fatalf("pass = %v", r)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("deadlock: the handler could not append an event")
	}
	if r := once(t, p, PassOptions{}); r != (Result{Dispatched: 1, Delivered: 1}) {
		t.Fatalf("next pass = %v", r)
	}
}

func TestRunPassesUntilCancelled(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	p := w.processor(t, &fakeHandler{name: "h"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var waits []time.Duration
	p.wait = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		if len(waits) == 3 {
			cancel()
		}
		return ctx.Err()
	}
	var passes int
	err := p.Run(ctx, 7*time.Second, PassOptions{}, func(_ Result, err error) {
		if err != nil {
			t.Errorf("pass error: %v", err)
		}
		passes++
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	if passes != 3 || len(waits) != 3 || waits[0] != 7*time.Second {
		t.Fatalf("passes = %d, waits = %v, want 3 passes and 3 waits of 7s", passes, waits)
	}
}

func TestRunReportsPassErrorsAndGoesOn(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	p := w.processor(t, &fakeHandler{name: "h"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := w.st.Close(); err != nil {
		t.Fatal(err)
	}

	var waits int
	p.wait = func(ctx context.Context, _ time.Duration) error {
		waits++
		if waits == 2 {
			cancel()
		}
		return ctx.Err()
	}
	var errs int
	err := p.Run(ctx, time.Second, PassOptions{}, func(_ Result, err error) {
		if err != nil {
			errs++
		}
	})
	if !errors.Is(err, context.Canceled) || errs != 2 {
		t.Fatalf("Run = %v with %d pass errors, want context.Canceled and 2", err, errs)
	}
}

func TestSleepContextStopsOnCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := sleepContext(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("sleepContext = %v, want context.Canceled", err)
	}
	if err := sleepContext(t.Context(), 0); err != nil {
		t.Fatalf("sleepContext = %v", err)
	}
}

func TestNewRefusesBadOptions(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	h := func(name string) Handler { return &fakeHandler{name: name} }
	cases := map[string]Options{
		"nil store":      {ProjectID: w.project},
		"zero project":   {Store: w.st},
		"empty name":     {Store: w.st, ProjectID: w.project, Handlers: []Handler{h("")}},
		"duplicate name": {Store: w.st, ProjectID: w.project, Handlers: []Handler{h("a"), h("a")}},
		"nil handler":    {Store: w.st, ProjectID: w.project, Handlers: []Handler{nil}},
	}
	for name, o := range cases {
		if _, err := New(o); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: New = %v, want domain.ErrInvalid", name, err)
		}
	}
	if _, err := New(Options{Store: w.st, ProjectID: w.project, Handlers: []Handler{h("a"), h("b")}}); err != nil {
		t.Fatalf("New with good options: %v", err)
	}
}

func TestPassOnADeletedProjectFailsAsNotFound(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	h := &fakeHandler{name: "fake"}
	p := w.processor(t, h)
	once(t, p, PassOptions{})
	w.append(t, event.TaskCreated)
	h.fn = func(ctx context.Context, _ event.Event) error {
		_, err := w.st.DeleteProject(ctx, w.project)
		return err
	}
	// The delivery in hand, then a later pass of the same processor.
	for range 2 {
		if _, err := p.Once(t.Context(), PassOptions{}); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Once = %v, want ErrNotFound", err)
		}
	}
	if seen := h.Seen(); len(seen) != 1 {
		t.Errorf("handled %v, want the one delivery", seen)
	}
}

type deletingIndexer struct{ project int64 }

func (d deletingIndexer) EmbedOwner(ctx context.Context, st store.Store, _ store.Owner) (int, error) {
	_, err := st.DeleteProject(ctx, d.project)
	return 0, err
}

func TestIndexingADeletedProjectFailsAsNotFound(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	if err := w.st.EnqueueIndex(t.Context(), w.project, store.Owner{Kind: domain.KindTask, ID: 1}, t0); err != nil {
		t.Fatal(err)
	}
	p := w.processorWith(t, Options{Indexer: deletingIndexer{w.project}})
	if _, err := p.Once(t.Context(), PassOptions{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Once = %v, want ErrNotFound", err)
	}
}
