package processor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/store"
)

func TestOneBatchPassLeavesTheRest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	h := &fakeHandler{name: "h"}
	embedded := 0
	p := w.processorWith(t, Options{Batch: passBatch, Handlers: []Handler{h}, Indexer: funcIndexer(func(store.Owner) error {
		embedded++
		return nil
	})})
	once(t, p, PassOptions{})
	for range passRows {
		w.append(t, event.TaskCreated)
	}
	w.enqueueTasks(t, passRows)

	for i, want := range []struct {
		n    int
		more bool
	}{{passBatch, true}, {passBatch, true}, {passRows - 2*passBatch, false}} {
		got := once(t, p, PassOptions{OneBatch: true})
		if got.Delivered != want.n || got.Embedded != want.n || got.More != want.more {
			t.Errorf("pass %d = %+v, want %d of each and more %t", i, got, want.n, want.more)
		}
	}
	if len(h.Seen()) != passRows || embedded != passRows {
		t.Errorf("handled %d and embedded %d, want %d", len(h.Seen()), embedded, passRows)
	}
}

func TestRegisterSkipsHistoryButNotWhatFollows(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	h := &fakeHandler{name: "h"}
	p := w.processor(t, h)
	w.append(t, event.TaskCreated)
	if err := p.Register(t.Context()); err != nil {
		t.Fatal(err)
	}
	later := w.append(t, event.TaskCreated)
	// Registering again must not move the mark past it.
	if err := p.Register(t.Context()); err != nil {
		t.Fatal(err)
	}
	once(t, p, PassOptions{})
	wantIDs(t, "handled", h.Seen(), later.ID)
}

func TestIndexRowQueuedAfreshWhileInHandIsNotAnError(t *testing.T) {
	t.Parallel()
	for name, result := range map[string]error{"embedded": nil, "failed": errEmbedDown} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			requeued := false
			p := w.processorWith(t, Options{Indexer: funcIndexer(func(o store.Owner) error {
				if requeued {
					return nil
				}
				requeued = true
				if err := w.st.CompleteIndexOwner(context.Background(), o); err != nil {
					return err
				}
				if err := w.st.EnqueueIndex(context.Background(), w.project, o, w.clock.Now().Add(time.Hour)); err != nil {
					return err
				}
				return result
			})})
			w.enqueueTasks(t, 1)
			once(t, p, PassOptions{})
			wantAttempts(t, w.indexAttempts(t), 1, 0)
		})
	}
}

func TestDeletedProjectDeliveryFailureStaysNotFound(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	h := &fakeHandler{name: "h"}
	p := w.processor(t, h)
	once(t, p, PassOptions{})
	w.append(t, event.TaskCreated)
	h.fn = func(ctx context.Context, _ event.Event) error {
		if _, err := w.st.DeleteProject(ctx, w.project); err != nil {
			return err
		}
		return errors.New("receiver down")
	}
	if _, err := p.Once(t.Context(), PassOptions{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Once = %v, want ErrNotFound", err)
	}
}

func TestDeletedProjectIndexFailureStaysNotFound(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	p := w.processorWith(t, Options{Indexer: funcIndexer(func(store.Owner) error {
		if _, err := w.st.DeleteProject(context.Background(), w.project); err != nil {
			return err
		}
		return errEmbedDown
	})})
	if err := w.st.EnqueueIndex(t.Context(), w.project, store.Owner{Kind: domain.KindTask, ID: 1}, w.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Once(t.Context(), PassOptions{}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Once = %v, want ErrNotFound", err)
	}
}
