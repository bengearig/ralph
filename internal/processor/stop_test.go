package processor

import (
	"context"
	"errors"
	"testing"

	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

type ctxIndexer func(ctx context.Context) error

func (f ctxIndexer) EmbedOwner(ctx context.Context, _ store.Store, _ store.Owner) (int, error) {
	return 0, f(ctx)
}

// claims counts the deliveries and inbox rows that are claimed.
func (w *world) claims(t *testing.T) int {
	t.Helper()
	var n int
	if err := w.db.QueryRowContext(t.Context(),
		`SELECT (SELECT count(*) FROM event_deliveries WHERE claimed_until != '') +
		        (SELECT count(*) FROM index_inbox WHERE claimed_until != '')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// queued marks h as registered and records events for it.
func (w *world) queued(t *testing.T, p *Processor, n int) []event.Event {
	t.Helper()
	if err := p.Register(t.Context()); err != nil {
		t.Fatal(err)
	}
	events := make([]event.Event, n)
	for i := range events {
		events[i] = w.append(t, event.TaskCreated)
	}
	return events
}

func (w *world) wantUntouched(t *testing.T, events []event.Event) {
	t.Helper()
	for _, e := range events {
		if r := w.row(t, e.ID, "h"); r.delivered || r.attempts != 0 || r.lastError != "" {
			t.Errorf("delivery of event %d = %+v, want it never attempted", e.ID, r)
		}
	}
	if n := w.claims(t); n != 0 {
		t.Errorf("%d rows still claimed", n)
	}
}

func TestStoppedPassStartsNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	h := &fakeHandler{name: "h"}
	p := w.processorWith(t, Options{Handlers: []Handler{h}, Indexer: ctxIndexer(func(context.Context) error {
		t.Error("embedded after the stop")
		return nil
	})})
	w.queued(t, p, 2)
	w.enqueueTasks(t, 2)
	stop := make(chan struct{})
	close(stop)

	if res := once(t, p, PassOptions{Stop: stop}); res != (Result{}) {
		t.Errorf("result = %+v, want nothing done", res)
	}
	if n := w.deliveryCount(t, "h"); n != 0 || len(h.Seen()) != 0 {
		t.Errorf("%d dispatched and %v handled, want none", n, h.Seen())
	}
	wantAttempts(t, w.indexAttempts(t), 2, 0)
}

func TestStopFinishesTheDeliveryInHand(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	stop := make(chan struct{})
	h := &fakeHandler{name: "h", fn: func(context.Context, event.Event) error {
		close(stop)
		return nil
	}}
	p := w.processor(t, h)
	events := w.queued(t, p, 3)

	res := once(t, p, PassOptions{Stop: stop})
	if res.Delivered != 1 || res.Failed != 0 {
		t.Errorf("result = %+v, want 1 delivered", res)
	}
	wantIDs(t, "handled", h.Seen(), events[0].ID)
	if !w.row(t, events[0].ID, "h").delivered {
		t.Error("the delivery in hand was not recorded")
	}
	w.wantUntouched(t, events[1:])
}

func TestCutOffDeliveryIsGivenBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx, cut := context.WithCancel(t.Context())
	defer cut()
	h := &fakeHandler{name: "h", fn: func(ctx context.Context, _ event.Event) error {
		cut()
		return ctx.Err()
	}}
	p := w.processor(t, h)
	events := w.queued(t, p, 3)

	res, err := p.Once(ctx, PassOptions{Stop: make(chan struct{})})
	if !errors.Is(err, context.Canceled) || res.Delivered != 0 || res.Failed != 0 {
		t.Errorf("Once = %+v, %v; want it cancelled with nothing counted", res, err)
	}
	wantIDs(t, "handled", h.Seen(), events[0].ID)
	w.wantUntouched(t, events)
}

func TestDeliveryThatSucceedsWhileCutOffIsRecorded(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx, cut := context.WithCancel(t.Context())
	defer cut()
	h := &fakeHandler{name: "h", fn: func(context.Context, event.Event) error {
		cut()
		return nil
	}}
	p := w.processor(t, h)
	events := w.queued(t, p, 2)

	res, err := p.Once(ctx, PassOptions{Stop: make(chan struct{})})
	if !errors.Is(err, context.Canceled) || res.Delivered != 1 {
		t.Errorf("Once = %+v, %v; want 1 delivered and the cancellation", res, err)
	}
	if !w.row(t, events[0].ID, "h").delivered {
		t.Error("the success was not recorded")
	}
	w.wantUntouched(t, events[1:])
}

func TestCancelledPassWithoutStopLeavesItsClaims(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx, cut := context.WithCancel(t.Context())
	defer cut()
	h := &fakeHandler{name: "h", fn: func(ctx context.Context, _ event.Event) error {
		cut()
		return ctx.Err()
	}}
	p := w.processor(t, h)
	w.queued(t, p, 2)

	if _, err := p.Once(ctx, PassOptions{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Once = %v, want the cancellation", err)
	}
	if n := w.claims(t); n != 2 {
		t.Errorf("%d rows claimed, want 2 left to expire", n)
	}
}

func TestStopFinishesTheIndexItemInHand(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	stop := make(chan struct{})
	h := &fakeHandler{name: "h"}
	p := w.processorWith(t, Options{Handlers: []Handler{h}, Indexer: ctxIndexer(func(context.Context) error {
		close(stop)
		return nil
	})})
	events := w.queued(t, p, 1)
	w.enqueueTasks(t, 3)

	res := once(t, p, PassOptions{Stop: stop})
	if res.Embedded != 1 || res.Delivered != 0 || len(h.Seen()) != 0 {
		t.Errorf("result = %+v, handled %v; want 1 embedded and no delivery", res, h.Seen())
	}
	wantAttempts(t, w.indexAttempts(t), 2, 0)
	w.wantUntouched(t, events)
}

func TestCutOffIndexItemIsGivenBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx, cut := context.WithCancel(t.Context())
	defer cut()
	p := w.processorWith(t, Options{Indexer: ctxIndexer(func(ctx context.Context) error {
		cut()
		return ctx.Err()
	})})
	w.enqueueTasks(t, 3)

	res, err := p.Once(ctx, PassOptions{Stop: make(chan struct{})})
	if !errors.Is(err, context.Canceled) || res.Embedded != 0 || res.Failed != 0 {
		t.Errorf("Once = %+v, %v; want it cancelled with nothing counted", res, err)
	}
	wantAttempts(t, w.indexAttempts(t), 3, 0)
	if n := w.claims(t); n != 0 {
		t.Errorf("%d rows still claimed", n)
	}
}
