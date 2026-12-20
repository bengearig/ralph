package notifier

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/processor"
	"github.com/bengearig/ralph/internal/store/sqlite"
)

type fake struct {
	name  string
	types []event.Type
	fn    func(context.Context, event.Event) error

	mu   sync.Mutex
	seen []event.Event
}

func (f *fake) Name() string        { return f.name }
func (f *fake) Types() []event.Type { return f.types }

func (f *fake) Notify(ctx context.Context, e event.Event) error {
	f.mu.Lock()
	f.seen = append(f.seen, e)
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn(ctx, e)
	}
	return nil
}

func (f *fake) Seen() []event.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

func TestHandlerForwardsNameTypesAndHandle(t *testing.T) {
	t.Parallel()
	n := &fake{name: "hook", types: []event.Type{event.TaskCreated, event.TaskDeleted}}
	h := Handler(n)
	if got := h.Name(); got != "hook" {
		t.Errorf("Name = %q, want hook", got)
	}
	if got := h.Types(); !slices.Equal(got, n.types) {
		t.Errorf("Types = %v, want %v", got, n.types)
	}
	e := event.Event{ID: 7, Type: event.TaskCreated}
	if err := h.Handle(t.Context(), e); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if seen := n.Seen(); len(seen) != 1 || seen[0].ID != 7 {
		t.Errorf("Notify saw %+v, want event 7", seen)
	}
}

func TestHandlerPropagatesError(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	h := Handler(&fake{name: "hook", fn: func(context.Context, event.Event) error { return boom }})
	if err := h.Handle(t.Context(), event.Event{}); !errors.Is(err, boom) {
		t.Errorf("Handle = %v, want %v", err, boom)
	}
}

func TestHandlersRefuseNilEmptyAndDuplicate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		ns   []Notifier
		want string
	}{
		{"nil", []Notifier{&fake{name: "a"}, nil}, "nil"},
		{"empty name", []Notifier{&fake{name: ""}}, "empty name"},
		{"duplicate", []Notifier{&fake{name: "a"}, &fake{name: "a"}}, `duplicate notifier name "a"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := Handlers(tt.ns)
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
			if got := err.Error(); !strings.Contains(got, tt.want) {
				t.Errorf("err = %q, want it to mention %q", got, tt.want)
			}
		})
	}

	hs, err := Handlers([]Notifier{&fake{name: "b"}, &fake{name: "a"}, &fake{name: "c"}})
	if err != nil {
		t.Fatalf("valid list: %v", err)
	}
	var got []string
	for _, h := range hs {
		got = append(got, h.Name())
	}
	if !slices.Equal(got, []string{"b", "a", "c"}) {
		t.Errorf("names = %v, want the given order", got)
	}
	if hs, err := Handlers(nil); err != nil || len(hs) != 0 {
		t.Errorf("empty list = %v, %v, want none and no error", hs, err)
	}
}

func deliveryRow(t *testing.T, db *sql.DB, eventID int64, consumer string) (delivered bool, attempts int) {
	t.Helper()
	var did string
	err := db.QueryRowContext(t.Context(),
		`SELECT attempts, delivered_at FROM event_deliveries WHERE event_id = ? AND consumer = ?`,
		eventID, consumer).Scan(&attempts, &did)
	if err != nil {
		t.Fatalf("delivery of event %d to %s: %v", eventID, consumer, err)
	}
	return did != "", attempts
}

func TestNotifierRunsThroughProcessor(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ralph.db")
	st, err := sqlite.Open(ctx, path, sqlite.WithoutSync())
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
	if err := st.CreateProject(ctx, &p); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	now := time.Date(2031, 1, 2, 3, 4, 5, 0, time.UTC)
	var calls int
	n := &fake{name: "hook", fn: func(context.Context, event.Event) error {
		calls++
		if calls == 1 {
			return errors.New("down")
		}
		return nil
	}}
	hs, err := Handlers([]Notifier{n})
	if err != nil {
		t.Fatal(err)
	}
	backoff := time.Minute
	proc, err := processor.New(processor.Options{
		Store: st, ProjectID: p.ID, Handlers: hs,
		Clock:   func() time.Time { return now },
		Backoff: func(int) time.Duration { return backoff },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := proc.Once(ctx, processor.PassOptions{}); err != nil {
		t.Fatalf("first pass: %v", err)
	}

	e := event.Event{
		ProjectID: p.ID, Type: event.TaskCreated, Version: event.Version(event.TaskCreated),
		Kind: event.TaskCreated.Kind(), ResourceID: 1, Payload: json.RawMessage(`{"resource":{"id":1}}`),
	}
	if err := st.AppendEvent(ctx, &e); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}

	res, err := proc.Once(ctx, processor.PassOptions{})
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if res.Dispatched != 1 || res.Delivered != 0 || res.Failed != 1 {
		t.Fatalf("second pass = %v, want 1 dispatched, 0 delivered, 1 failed", res)
	}
	if delivered, attempts := deliveryRow(t, db, e.ID, "hook"); delivered || attempts != 1 {
		t.Fatalf("after failure: delivered=%v attempts=%d, want pending after 1 attempt", delivered, attempts)
	}

	res, err = proc.Once(ctx, processor.PassOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivered != 0 || len(n.Seen()) != 1 {
		t.Fatalf("before backoff: %v, %d calls, want no retry", res, len(n.Seen()))
	}

	now = now.Add(backoff)
	res, err = proc.Once(ctx, processor.PassOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Delivered != 1 || res.Failed != 0 {
		t.Errorf("after backoff = %v, want 1 delivered", res)
	}
	if delivered, attempts := deliveryRow(t, db, e.ID, "hook"); !delivered || attempts != 2 {
		t.Errorf("delivered=%v attempts=%d, want delivered after 2 attempts", delivered, attempts)
	}
	if seen := n.Seen(); len(seen) != 2 || seen[1].ID != e.ID {
		t.Errorf("Notify saw %d events, want event %d twice", len(seen), e.ID)
	}
}
