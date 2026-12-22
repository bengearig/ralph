package watch

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/store"
)

type fakeTicker struct {
	c       chan time.Time
	mu      sync.Mutex
	stopped int
}

func (f *fakeTicker) C() <-chan time.Time { return f.c }

func (f *fakeTicker) Stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped++
}

func (f *fakeTicker) stops() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopped
}

// fakeClock hands out one pre-made unbuffered ticker per period, so a send
// completes only once Run has received it and finished the previous work.
type fakeClock struct {
	now     time.Time
	tickers map[time.Duration]*fakeTicker
}

func newFakeClock(periods ...time.Duration) *fakeClock {
	c := &fakeClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), tickers: map[time.Duration]*fakeTicker{}}
	for _, p := range periods {
		c.tickers[p] = &fakeTicker{c: make(chan time.Time)}
	}
	return c
}

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) NewTicker(d time.Duration) Ticker { return c.tickers[d] }

type updateCall struct{ prev, cur *Snapshot }

type fakeRenderer struct {
	mu       sync.Mutex
	starts   int
	stops    int
	ticks    []time.Time
	updates  []updateCall
	notices  []string
	startErr error
	updErr   error
	tickErr  error
	stopErr  error
}

func (f *fakeRenderer) Start() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	return f.startErr
}

func (f *fakeRenderer) Update(prev, cur *Snapshot) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, updateCall{prev, cur})
	return f.updErr
}

func (f *fakeRenderer) Tick(now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ticks = append(f.ticks, now)
	return f.tickErr
}

func (f *fakeRenderer) Notice(m string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notices = append(f.notices, m)
	return nil
}

func (f *fakeRenderer) Stop() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops++
	return f.stopErr
}

func (f *fakeRenderer) snapshot() (updates []updateCall, notices []string, stops int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]updateCall(nil), f.updates...), append([]string(nil), f.notices...), f.stops
}

type step struct {
	snap Snapshot
	err  error
}

// scripted yields steps in order, then repeats the last.
func scripted(steps ...step) Source {
	var mu sync.Mutex
	i := 0
	return func(context.Context) (Snapshot, error) {
		mu.Lock()
		defer mu.Unlock()
		s := steps[min(i, len(steps)-1)]
		i++
		return s.snap, s.err
	}
}

func snap(text string) step {
	return step{snap: Snapshot{Text: text, JSON: []byte(`{"t":"` + text + `"}`)}}
}

const testInterval = time.Second

type harness struct {
	t      *testing.T
	clock  *fakeClock
	r      *fakeRenderer
	cancel context.CancelFunc
	done   chan error
}

func start(t *testing.T, src Source, untilDone bool, r *fakeRenderer) *harness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return startCtx(t, ctx, cancel, src, untilDone, r)
}

func startCtx(t *testing.T, ctx context.Context, cancel context.CancelFunc, src Source, untilDone bool, r *fakeRenderer) *harness {
	t.Helper()
	h := &harness{t: t, clock: newFakeClock(testInterval, TickPeriod), r: r, cancel: cancel, done: make(chan error, 1)}
	go func() {
		h.done <- Run(ctx, src, Options{Interval: testInterval, UntilDone: untilDone, Clock: h.clock}, r)
	}()
	return h
}

// poll fires a poll tick and then a render tick; the latter is received only
// after the poll finished, so the poll's effects are visible afterwards.
func (h *harness) poll() {
	h.t.Helper()
	h.send(testInterval)
	h.send(TickPeriod)
}

func (h *harness) send(p time.Duration) {
	h.t.Helper()
	select {
	case h.clock.tickers[p].c <- h.clock.now:
	case err := <-h.done:
		h.done <- err
	}
}

func (h *harness) wait() error {
	h.t.Helper()
	return <-h.done
}

func TestRunFirstPollImmediate(t *testing.T) {
	t.Parallel()
	r := &fakeRenderer{}
	h := start(t, scripted(snap("a")), false, r)
	h.send(TickPeriod)
	updates, notices, _ := r.snapshot()
	if len(updates) != 1 || updates[0].prev != nil || updates[0].cur.Text != "a" || len(notices) != 0 {
		t.Fatalf("updates = %+v, notices = %v; want one Update(nil, a)", updates, notices)
	}
	if r.starts != 1 {
		t.Errorf("starts = %d, want 1", r.starts)
	}
	h.cancel()
	if err := h.wait(); !errors.Is(err, errs.ErrInterrupted) {
		t.Fatalf("err = %v, want ErrInterrupted", err)
	}
}

func TestRunOnlyChangesRender(t *testing.T) {
	t.Parallel()
	changedJSON := step{snap: Snapshot{Text: "b", JSON: []byte(`{"t":"other"}`)}}
	r := &fakeRenderer{}
	h := start(t, scripted(snap("a"), snap("a"), snap("b"), changedJSON, changedJSON), false, r)
	h.poll()
	if updates, _, _ := r.snapshot(); len(updates) != 1 {
		t.Fatalf("equal snapshot rendered: %d updates", len(updates))
	}
	h.poll()
	updates, _, _ := r.snapshot()
	if len(updates) != 2 || updates[1].prev.Text != "a" || updates[1].cur.Text != "b" {
		t.Fatalf("changed text: updates = %+v", updates)
	}
	h.poll()
	updates, _, _ = r.snapshot()
	if len(updates) != 3 || updates[2].prev.Text != "b" || string(updates[2].prev.JSON) != `{"t":"b"}` || string(updates[2].cur.JSON) != `{"t":"other"}` {
		t.Fatalf("changed JSON: updates = %+v", updates)
	}
	h.poll()
	if updates, _, _ := r.snapshot(); len(updates) != 3 {
		t.Fatalf("equal snapshot rendered: %d updates", len(updates))
	}
	h.cancel()
	_ = h.wait()
}

func TestRunUntilDone(t *testing.T) {
	t.Parallel()
	finished := step{snap: Snapshot{Text: "d", JSON: []byte(`{}`), State: Done}}

	r := &fakeRenderer{}
	h := start(t, scripted(snap("a"), finished), true, r)
	h.send(testInterval)
	if err := h.wait(); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	updates, _, stops := r.snapshot()
	if len(updates) != 2 || updates[1].cur.Text != "d" || stops != 1 {
		t.Fatalf("updates = %+v, stops = %d", updates, stops)
	}

	r2 := &fakeRenderer{}
	h2 := start(t, scripted(snap("a"), finished), false, r2)
	h2.poll()
	h2.poll()
	select {
	case err := <-h2.done:
		t.Fatalf("watch ended without UntilDone: %v", err)
	default:
	}
	h2.cancel()
	_ = h2.wait()
}

func TestRunUntilDoneFirstPoll(t *testing.T) {
	t.Parallel()
	r := &fakeRenderer{}
	h := start(t, scripted(step{snap: Snapshot{Text: "d", JSON: []byte(`{}`), State: Done}}), true, r)
	if err := h.wait(); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if updates, _, _ := r.snapshot(); len(updates) != 1 {
		t.Fatalf("updates = %d, want 1", len(updates))
	}
}

func TestRunStuck(t *testing.T) {
	t.Parallel()
	r := &fakeRenderer{}
	h := start(t, scripted(step{snap: Snapshot{Text: "s", JSON: []byte(`{}`), State: Stuck}}), true, r)
	err := h.wait()
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want ErrNeedsHuman", err)
	}
	if err.Error() != "stopped: needs a person" {
		t.Errorf("message = %q", err.Error())
	}
	if updates, _, _ := r.snapshot(); len(updates) != 1 {
		t.Errorf("updates = %d, want 1", len(updates))
	}
}

func TestRunInterrupted(t *testing.T) {
	t.Parallel()
	t.Run("during the wait", func(t *testing.T) {
		t.Parallel()
		r := &fakeRenderer{}
		h := start(t, scripted(snap("a")), false, r)
		h.send(TickPeriod)
		h.cancel()
		if err := h.wait(); !errors.Is(err, errs.ErrInterrupted) {
			t.Fatalf("err = %v, want ErrInterrupted", err)
		}
		if _, _, stops := r.snapshot(); stops != 1 {
			t.Errorf("stops = %d, want 1", stops)
		}
		for p, tk := range h.clock.tickers {
			if tk.stops() != 1 {
				t.Errorf("ticker %v stopped %d times, want 1", p, tk.stops())
			}
		}
	})
	t.Run("during a fetch", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		src := func(context.Context) (Snapshot, error) {
			cancel()
			return Snapshot{Text: "a", JSON: []byte(`{}`)}, nil
		}
		r := &fakeRenderer{}
		h := startCtx(t, ctx, cancel, src, false, r)
		if err := h.wait(); !errors.Is(err, errs.ErrInterrupted) {
			t.Fatalf("err = %v, want ErrInterrupted", err)
		}
		updates, _, stops := r.snapshot()
		if len(updates) != 0 || stops != 1 {
			t.Errorf("updates = %d, stops = %d; want 0 and 1", len(updates), stops)
		}
	})
}

func TestRunTransientErrors(t *testing.T) {
	t.Parallel()
	locked := step{err: errors.New("database is locked\n  (SQLITE_BUSY)")}

	t.Run("after a snapshot", func(t *testing.T) {
		t.Parallel()
		r := &fakeRenderer{}
		h := start(t, scripted(snap("a"), locked, snap("b")), false, r)
		h.poll()
		_, notices, _ := r.snapshot()
		if len(notices) != 1 || notices[0] != "waiting: database is locked (SQLITE_BUSY)" {
			t.Fatalf("notices = %q", notices)
		}
		h.poll()
		updates, notices, _ := r.snapshot()
		if len(notices) != 2 || notices[1] != "" || len(updates) != 2 {
			t.Fatalf("notices = %q, updates = %d", notices, len(updates))
		}
		h.cancel()
		_ = h.wait()
	})
	t.Run("deadline exceeded", func(t *testing.T) {
		t.Parallel()
		r := &fakeRenderer{}
		h := start(t, scripted(snap("a"), step{err: context.DeadlineExceeded}), false, r)
		h.poll()
		if _, notices, _ := r.snapshot(); len(notices) != 1 || notices[0] != "waiting: context deadline exceeded" {
			t.Fatalf("notices = %q", notices)
		}
		h.cancel()
		_ = h.wait()
	})
	t.Run("busy store", func(t *testing.T) {
		t.Parallel()
		r := &fakeRenderer{}
		busy := step{err: fmt.Errorf("listing tasks: %w", store.ErrBusy)}
		h := start(t, scripted(snap("a"), busy), false, r)
		h.poll()
		if _, notices, _ := r.snapshot(); len(notices) != 1 || notices[0] != "waiting: "+busy.err.Error() {
			t.Fatalf("notices = %q", notices)
		}
		h.cancel()
		_ = h.wait()
	})
	t.Run("on the first poll", func(t *testing.T) {
		t.Parallel()
		h := start(t, scripted(locked), false, &fakeRenderer{})
		if err := h.wait(); err == nil || err.Error() != locked.err.Error() {
			t.Fatalf("err = %v, want %v", err, locked.err)
		}
	})
	t.Run("non-transient", func(t *testing.T) {
		t.Parallel()
		boom := errors.New("boom")
		r := &fakeRenderer{}
		h := start(t, scripted(snap("a"), step{err: boom}), false, r)
		h.send(testInterval)
		if err := h.wait(); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want boom", err)
		}
		if _, notices, stops := r.snapshot(); len(notices) != 0 || stops != 1 {
			t.Errorf("notices = %q, stops = %d", notices, stops)
		}
	})
}

func TestRunClosedOutput(t *testing.T) {
	t.Parallel()
	other := errors.New("other")
	tests := []struct {
		name string
		r    *fakeRenderer
		want error
	}{
		{"update", &fakeRenderer{updErr: syscall.EPIPE}, nil},
		{"start", &fakeRenderer{startErr: syscall.EPIPE}, nil},
		{"stop", &fakeRenderer{stopErr: syscall.EPIPE}, nil},
		{"update other", &fakeRenderer{updErr: other}, other},
		{"start other", &fakeRenderer{startErr: other}, other},
		{"stop other", &fakeRenderer{stopErr: other}, other},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			done := tt.r.stopErr != nil
			state := NotDone
			if done {
				state = Done
			}
			src := scripted(step{snap: Snapshot{Text: "a", JSON: []byte(`{}`), State: state}})
			h := start(t, src, done, tt.r)
			err := h.wait()
			if tt.want == nil && err != nil || tt.want != nil && !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if _, _, stops := tt.r.snapshot(); stops != 1 {
				t.Errorf("stops = %d, want 1", stops)
			}
		})
	}
}

func TestRunTicks(t *testing.T) {
	t.Parallel()
	r := &fakeRenderer{}
	h := start(t, scripted(snap("a")), false, r)
	h.send(TickPeriod)
	h.send(TickPeriod)
	h.cancel()
	if err := h.wait(); !errors.Is(err, errs.ErrInterrupted) {
		t.Fatalf("err = %v, want ErrInterrupted", err)
	}
	r.mu.Lock()
	ticks := append([]time.Time(nil), r.ticks...)
	r.mu.Unlock()
	if len(ticks) != 2 || !ticks[0].Equal(h.clock.now) || !ticks[1].Equal(h.clock.now) {
		t.Fatalf("ticks = %v, want two at %v", ticks, h.clock.now)
	}

	boom := errors.New("tick failed")
	r2 := &fakeRenderer{tickErr: boom}
	h2 := start(t, scripted(snap("a")), false, r2)
	h2.send(TickPeriod)
	if err := h2.wait(); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want tick failure", err)
	}
}

func TestOptionsValidate(t *testing.T) {
	t.Parallel()
	err := Options{Interval: 99 * time.Millisecond}.Validate()
	if err == nil || err.Error() != "interval must be at least 100ms" {
		t.Errorf("99ms: err = %v", err)
	}
	if err := (Options{Interval: MinInterval}).Validate(); err != nil {
		t.Errorf("100ms: err = %v", err)
	}
}

func TestSnapshotEqual(t *testing.T) {
	t.Parallel()
	a := Snapshot{Text: "x", JSON: []byte("1")}
	if !a.Equal(Snapshot{Text: "x", JSON: []byte("1"), State: Done}) {
		t.Error("state must not affect equality")
	}
	if a.Equal(Snapshot{Text: "y", JSON: []byte("1")}) || a.Equal(Snapshot{Text: "x", JSON: []byte("2")}) {
		t.Error("differing snapshots compared equal")
	}
}

func TestRealClock(t *testing.T) {
	t.Parallel()
	var c Clock = RealClock{}
	if c.Now().IsZero() {
		t.Error("zero time")
	}
	tk := c.NewTicker(time.Hour)
	tk.Stop()
	if tk.C() == nil {
		t.Error("nil channel")
	}
}
