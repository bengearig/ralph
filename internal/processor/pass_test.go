package processor

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

const (
	passBatch = 2
	passRows  = 5
)

// boundedOnce fails a pass that does not end instead of hanging the test.
func boundedOnce(t *testing.T, p *Processor, o PassOptions) Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	r, err := p.Once(ctx, o)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	return r
}

type funcIndexer func(store.Owner) error

func (f funcIndexer) EmbedOwner(_ context.Context, _ store.Store, o store.Owner) (int, error) {
	return 0, f(o)
}

func (w *world) enqueueTasks(t *testing.T, n int) {
	t.Helper()
	for i := range n {
		o := store.Owner{Kind: domain.KindTask, ID: int64(i + 1)}
		if err := w.st.EnqueueIndex(t.Context(), w.project, o, w.clock.Now()); err != nil {
			t.Fatalf("EnqueueIndex: %v", err)
		}
	}
}

func (w *world) indexAttempts(t *testing.T) []int {
	t.Helper()
	items, err := w.st.ListIndexItems(t.Context(), w.project, false, 0)
	if err != nil {
		t.Fatalf("ListIndexItems: %v", err)
	}
	out := []int{}
	for _, it := range items {
		out = append(out, it.Attempts)
	}
	return out
}

func wantAttempts(t *testing.T, got []int, rows, attempts int) {
	t.Helper()
	if want := slices.Repeat([]int{attempts}, rows); !slices.Equal(got, want) {
		t.Fatalf("attempts = %v, want %v", got, want)
	}
}

// passModes are the ways a failed row can become claimable within its own pass.
var passModes = []struct {
	name     string
	options  PassOptions
	duration time.Duration
}{
	{name: "retry now", options: PassOptions{RetryNow: true}},
	{name: "pass outlasting the backoff", duration: time.Hour},
}

func TestPassTriesEachFailingIndexItemOnce(t *testing.T) {
	t.Parallel()
	for _, m := range passModes {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			calls := 0
			p := w.processorWith(t, Options{Batch: passBatch, Indexer: funcIndexer(func(store.Owner) error {
				calls++
				w.clock.Advance(m.duration)
				return errEmbedDown
			})})
			w.enqueueTasks(t, passRows)

			for pass := 1; pass <= 2; pass++ {
				if r := boundedOnce(t, p, m.options); r != (Result{Failed: passRows}) {
					t.Fatalf("pass %d = %+v", pass, r)
				}
				if calls != pass*passRows {
					t.Fatalf("%d calls after pass %d, want %d", calls, pass, pass*passRows)
				}
				wantAttempts(t, w.indexAttempts(t), passRows, pass)
			}
		})
	}
}

func TestPassTriesEachFailingDeliveryOnce(t *testing.T) {
	t.Parallel()
	for _, m := range passModes {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			fail := func(context.Context, event.Event) error {
				w.clock.Advance(m.duration)
				return errors.New("down")
			}
			// Two handlers and an odd batch split the deliveries of an event across claims.
			a, b := &fakeHandler{name: "a", fn: fail}, &fakeHandler{name: "b", fn: fail}
			p := w.processorWith(t, Options{Handlers: []Handler{a, b}, Batch: 3})
			boundedOnce(t, p, PassOptions{})
			var ids []int64
			for range passRows {
				ids = append(ids, w.append(t, event.TaskCreated).ID)
			}

			for pass := 1; pass <= 2; pass++ {
				r := boundedOnce(t, p, m.options)
				if r.Failed != 2*passRows || r.Delivered != 0 {
					t.Fatalf("pass %d = %+v", pass, r)
				}
				for _, h := range []*fakeHandler{a, b} {
					want := slices.Concat(slices.Repeat([][]int64{ids}, pass)...)
					wantIDs(t, h.name+" saw", h.Seen(), want...)
					for _, id := range ids {
						if got := w.row(t, id, h.name).attempts; got != pass {
							t.Fatalf("event %d to %s: %d attempts after pass %d", id, h.name, got, pass)
						}
					}
				}
			}
		})
	}
}

func TestPassGoesOnPastFailedRows(t *testing.T) {
	t.Parallel()
	for _, m := range passModes {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			const rows = 7
			h := &fakeHandler{name: "h"}
			var bad []int64
			h.fn = func(_ context.Context, e event.Event) error {
				w.clock.Advance(m.duration)
				if slices.Contains(bad, e.ID) {
					return errors.New("bad event")
				}
				return nil
			}
			var indexed []int64
			p := w.processorWith(t, Options{Handlers: []Handler{h}, Batch: passBatch, Indexer: funcIndexer(func(o store.Owner) error {
				indexed = append(indexed, o.ID)
				w.clock.Advance(m.duration)
				if o.ID%3 != 0 {
					return errEmbedDown
				}
				return nil
			})})
			boundedOnce(t, p, PassOptions{})
			var ids []int64
			for i := range rows {
				ids = append(ids, w.append(t, event.TaskCreated).ID)
				if i%3 != 2 {
					bad = append(bad, ids[i])
				}
			}
			w.enqueueTasks(t, rows)

			r := boundedOnce(t, p, m.options)
			want := Result{Dispatched: rows, Delivered: 2, Embedded: 2, Failed: 2 * (rows - 2)}
			if r != want {
				t.Fatalf("pass = %+v, want %+v", r, want)
			}
			wantIDs(t, "handled", h.Seen(), ids...)
			wantIDs(t, "indexed", indexed, 1, 2, 3, 4, 5, 6, 7)
			wantAttempts(t, w.indexAttempts(t), rows-2, 1)
		})
	}
}

func TestPassTakesRowsQueuedDuringIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var indexed []int64
	p := w.processorWith(t, Options{Batch: passBatch, Indexer: funcIndexer(func(o store.Owner) error {
		indexed = append(indexed, o.ID)
		if o.ID == 1 {
			late := store.Owner{Kind: domain.KindTask, ID: 100}
			if err := w.st.EnqueueIndex(t.Context(), w.project, late, w.clock.Now()); err != nil {
				t.Errorf("EnqueueIndex: %v", err)
			}
		}
		return errEmbedDown
	})})
	w.enqueueTasks(t, passBatch)

	if r := boundedOnce(t, p, PassOptions{RetryNow: true}); r != (Result{Failed: passBatch + 1}) {
		t.Fatalf("pass = %+v", r)
	}
	wantIDs(t, "indexed", indexed, 1, 2, 100)
}

func TestRetryNowPassTriesAFailedOwnerQueuedAgainDuringItAndEnds(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	var indexed []int64
	p := w.processorWith(t, Options{Batch: passBatch, Indexer: funcIndexer(func(o store.Owner) error {
		indexed = append(indexed, o.ID)
		if o.ID == 2 {
			failed := store.Owner{Kind: domain.KindTask, ID: 1}
			if err := w.st.EnqueueIndex(t.Context(), w.project, failed, w.clock.Now()); err != nil {
				t.Errorf("EnqueueIndex: %v", err)
			}
		}
		return errEmbedDown
	})})
	w.enqueueTasks(t, passBatch)

	if r := boundedOnce(t, p, PassOptions{RetryNow: true}); r != (Result{Failed: passBatch + 1}) {
		t.Fatalf("pass = %+v", r)
	}
	wantIDs(t, "indexed", indexed, 1, 2, 1)
	if got := w.indexAttempts(t); !slices.Equal(got, []int{2, 1}) {
		t.Fatalf("attempts, newest first = %v, want [2 1]", got)
	}
}
