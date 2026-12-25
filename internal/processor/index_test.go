package processor

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/store"
)

var errEmbedDown = errors.New("embedder down")

type indexWorld struct {
	*world
	fake  *fake.Embedder
	index *search.Index
}

func newIndexWorld(t *testing.T) *indexWorld {
	t.Helper()
	w := newWorld(t)
	f := fake.New()
	return &indexWorld{world: w, fake: f, index: &search.Index{Embedder: f, Chunker: search.Chunker{MaxChars: 200, OverlapChars: 20}}}
}

func (w *indexWorld) processor(t *testing.T) *Processor {
	t.Helper()
	return w.processorWith(t, Options{Indexer: w.index})
}

// queue creates an initiative, chunks it and queues it in the inbox.
func (w *indexWorld) queue(t *testing.T, title string) store.Owner {
	t.Helper()
	ctx := t.Context()
	i := domain.Initiative{ProjectID: w.project, Slug: strings.ToLower(title), Title: title, Brief: "brief of " + title}
	if err := w.st.CreateInitiative(ctx, &i); err != nil {
		t.Fatalf("CreateInitiative: %v", err)
	}
	o := store.Owner{Kind: domain.KindInitiative, ID: i.ID}
	if _, err := w.index.Chunk(ctx, w.st, search.Item{Owner: o, InitiativeID: i.ID, Title: i.Title, Body: i.Brief}); err != nil {
		t.Fatalf("Chunk: %v", err)
	}
	if err := w.st.EnqueueIndex(ctx, w.project, o, w.clock.Now()); err != nil {
		t.Fatalf("EnqueueIndex: %v", err)
	}
	return o
}

type inboxRow struct {
	attempts  int
	lastError string
	next      time.Time
}

func (w *indexWorld) rows(t *testing.T) []inboxRow {
	t.Helper()
	res, err := w.db.QueryContext(t.Context(), `SELECT attempts, last_error, next_attempt_at FROM index_inbox ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Close() }()
	var out []inboxRow
	for res.Next() {
		var r inboxRow
		var next string
		if err := res.Scan(&r.attempts, &r.lastError, &next); err != nil {
			t.Fatal(err)
		}
		if r.next, err = time.Parse(time.RFC3339Nano, next); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := res.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func (w *indexWorld) onlyRow(t *testing.T) inboxRow {
	t.Helper()
	rows := w.rows(t)
	if len(rows) != 1 {
		t.Fatalf("inbox rows = %+v, want exactly one", rows)
	}
	return rows[0]
}

func TestPassDrainsIndexInbox(t *testing.T) {
	t.Parallel()
	w := newIndexWorld(t)
	o := w.queue(t, "Search")
	once(t, w.processor(t), PassOptions{})

	if got := w.rows(t); len(got) != 0 {
		t.Fatalf("inbox after a pass = %+v, want empty", got)
	}
	chunks, err := w.st.OwnerChunks(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) == 0 {
		t.Fatal("owner has no chunks")
	}
	for _, c := range chunks {
		if c.Embedding == nil || c.Model != "fake/bow" {
			t.Errorf("chunk %d: model %q, embedded %v; want embedded with fake/bow", c.Seq, c.Model, c.Embedding != nil)
		}
	}
}

func TestIndexErrorIsWhatIsRecordedForAFailure(t *testing.T) {
	t.Parallel()
	w := newIndexWorld(t)
	w.fake.FailWith(errEmbedDown)
	w.queue(t, "Search")
	var log strings.Builder
	p := w.processorWith(t, Options{
		Indexer:    w.index,
		IndexError: func(error) string { return "for clients" },
		Log:        slog.New(slog.NewTextHandler(&log, nil)),
	})

	once(t, p, PassOptions{})
	if r := w.onlyRow(t); r.lastError != "for clients" {
		t.Errorf("recorded %q", r.lastError)
	}
	if !strings.Contains(log.String(), errEmbedDown.Error()) {
		t.Errorf("the log lacks the error: %s", log.String())
	}
}

func TestIndexFailureKeepsRow(t *testing.T) {
	t.Parallel()
	w := newIndexWorld(t)
	w.fake.FailWith(errEmbedDown)
	w.queue(t, "Search")
	p := w.processor(t)

	once(t, p, PassOptions{})
	r := w.onlyRow(t)
	if r.lastError != errEmbedDown.Error() || r.attempts != 1 || !r.next.Equal(t0.Add(30*time.Second)) {
		t.Fatalf("row after one failure = %+v, want the error, attempts 1, next in 30 seconds", r)
	}
	calls := w.fake.Calls()

	once(t, p, PassOptions{})
	w.clock.Advance(29 * time.Second)
	once(t, p, PassOptions{})
	if got := w.fake.Calls(); got != calls {
		t.Errorf("embedder calls = %d, want %d: a pass before the next attempt must not call it", got, calls)
	}

	w.clock.Advance(time.Second)
	once(t, p, PassOptions{})
	r = w.onlyRow(t)
	if r.attempts != 2 || !r.next.Equal(w.clock.Now().Add(60*time.Second)) {
		t.Fatalf("row after a second failure = %+v, want attempts 2, next in 60 seconds", r)
	}
	if got := w.fake.Calls(); got != calls+1 {
		t.Errorf("embedder calls = %d, want %d", got, calls+1)
	}
}

func TestIndexMissingOwnerRemoved(t *testing.T) {
	t.Parallel()
	w := newIndexWorld(t)
	gone := store.Owner{Kind: domain.KindDocument, ID: 4242}
	if err := w.st.EnqueueIndex(t.Context(), w.project, gone, w.clock.Now()); err != nil {
		t.Fatal(err)
	}
	once(t, w.processor(t), PassOptions{})
	if got := w.rows(t); len(got) != 0 {
		t.Fatalf("inbox = %+v, want the missing owner removed", got)
	}
	if got := w.fake.Calls(); got != 0 {
		t.Errorf("embedder calls = %d, want 0", got)
	}
}

type notFoundIndexer struct{}

func (notFoundIndexer) EmbedOwner(context.Context, store.Store, store.Owner) (int, error) {
	return 0, store.ErrNotFound
}

func TestIndexNotFoundErrorRemovesRow(t *testing.T) {
	t.Parallel()
	w := newIndexWorld(t)
	w.queue(t, "Search")
	once(t, w.processorWith(t, Options{Indexer: notFoundIndexer{}}), PassOptions{})
	if got := w.rows(t); len(got) != 0 {
		t.Fatalf("inbox = %+v, want empty", got)
	}
}

type indexerFunc func(context.Context, store.Store, store.Owner) (int, error)

func (f indexerFunc) EmbedOwner(ctx context.Context, st store.Store, o store.Owner) (int, error) {
	return f(ctx, st, o)
}

// rewrite replaces the owner's chunks and queues it, as a write does.
func (w *indexWorld) rewrite(ctx context.Context, st store.Store, o store.Owner, body string) error {
	return st.InTx(ctx, func(tx store.Store) error {
		if _, err := w.index.Chunk(ctx, tx, search.Item{Owner: o, InitiativeID: o.ID, Title: "Rewritten", Body: body}); err != nil {
			return err
		}
		return tx.EnqueueIndex(ctx, w.project, o, w.clock.Now())
	})
}

func TestIndexOwnerRewrittenDuringEmbeddingStaysQueued(t *testing.T) {
	t.Parallel()
	for name, result := range map[string]error{
		"replaced chunk not found": store.ErrNotFound,
		"embedded":                 nil,
		"embedder failed":          errEmbedDown,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newIndexWorld(t)
			o := w.queue(t, "Search")
			indexer := indexerFunc(func(ctx context.Context, st store.Store, o store.Owner) (int, error) {
				if err := w.rewrite(ctx, st, o, "newer text"); err != nil {
					return 0, err
				}
				return 0, result
			})
			once(t, w.processorWith(t, Options{Indexer: indexer}), PassOptions{})
			if r := w.onlyRow(t); r.lastError != "" {
				t.Fatalf("row = %+v, want no error", r)
			}

			once(t, w.processor(t), PassOptions{})
			if got := w.rows(t); len(got) != 0 {
				t.Fatalf("inbox after a later pass = %+v, want empty", got)
			}
			chunks, err := w.st.OwnerChunks(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			if len(chunks) == 0 {
				t.Fatal("owner has no chunks")
			}
			for _, c := range chunks {
				if !strings.Contains(c.Text, "newer text") || c.Embedding == nil {
					t.Errorf("chunk %d: text %q, embedded %v; want the new text embedded", c.Seq, c.Text, c.Embedding != nil)
				}
			}
		})
	}
}

func TestIndexOwnerDeletedDuringEmbeddingLeavesNoRow(t *testing.T) {
	t.Parallel()
	for name, requeued := range map[string]bool{"deleted": false, "rewritten then deleted": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newIndexWorld(t)
			w.queue(t, "Search")
			indexer := indexerFunc(func(ctx context.Context, st store.Store, o store.Owner) (int, error) {
				if requeued {
					if err := w.rewrite(ctx, st, o, "newer text"); err != nil {
						return 0, err
					}
				}
				if err := st.DeleteInitiative(ctx, o.ID); err != nil {
					return 0, err
				}
				return 0, store.ErrNotFound
			})
			once(t, w.processorWith(t, Options{Indexer: indexer}), PassOptions{})
			if got := w.rows(t); len(got) != 0 {
				t.Fatalf("inbox = %+v, want empty", got)
			}
		})
	}
}

func TestRetryNowIndexesBeforeNextAttempt(t *testing.T) {
	t.Parallel()
	w := newIndexWorld(t)
	w.fake.FailWith(errEmbedDown)
	w.queue(t, "Search")
	p := w.processor(t)
	once(t, p, PassOptions{})
	w.fake.FailWith(nil)
	once(t, p, PassOptions{})
	if got := w.rows(t); len(got) != 1 {
		t.Fatalf("a plain pass drained a row that is not due: %+v", got)
	}
	once(t, p, PassOptions{RetryNow: true})
	if got := w.rows(t); len(got) != 0 {
		t.Fatalf("inbox after a retry-now pass = %+v, want empty", got)
	}
}

func TestIndexFailureDoesNotStopDelivery(t *testing.T) {
	t.Parallel()
	w := newIndexWorld(t)
	w.fake.FailWith(errEmbedDown)
	w.queue(t, "Search")
	h := &fakeHandler{name: "h"}
	p := w.processorWith(t, Options{Indexer: w.index, Handlers: []Handler{h}})
	once(t, p, PassOptions{})
	e := w.append(t, event.TaskCreated)
	once(t, p, PassOptions{})
	wantIDs(t, "delivered", h.Seen(), e.ID)
}
