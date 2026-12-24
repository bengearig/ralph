package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/event"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/notifier"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/webhook"
)

// newAutoEnv is a project embedding through baseURL, with the given processor settings.
func newAutoEnv(t *testing.T, baseURL, processor string) *planEnv {
	t.Helper()
	return newProjectEnv(t, fmt.Sprintf("embeddings:\n  provider: ollama\n  ollama:\n    base_url: %q\nprocessor:\n%s", baseURL, processor))
}

// setProject replaces the project configuration.
func (e *planEnv) setProject(yaml string) {
	e.t.Helper()
	if err := os.WriteFile(config.ProjectPath(e.rt.WorkDir), []byte(yaml), 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// queueOwner writes a document while the embedder is down, so its owner is queued.
func queueOwner(e *planEnv, srv *embedServer) {
	e.t.Helper()
	srv.down.Store(true)
	e.mustRun("doc", "create", "Migrations", "--kind", "note", "--body", "how the sqlite migrations run")
	srv.down.Store(false)
	if e.inboxLen() == 0 {
		e.t.Fatal("inbox is empty, want the written owner")
	}
}

func TestProcessOnce(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newAutoEnv(t, srv.URL, "  auto: false\n")

	if out := e.mustRun("process", "--once"); out != "processed: 0 embedded, 0 delivered, 0 failed\n" {
		t.Errorf("nothing queued: output = %q", out)
	}

	queueOwner(e, srv)
	if out := e.mustRun("process", "--once"); out != "processed: 1 embedded, 1 delivered, 0 failed\n" {
		t.Errorf("output = %q, want 1 embedded and the event delivered", out)
	}
	if got := e.inboxLen(); got != 0 {
		t.Errorf("inbox = %d, want empty", got)
	}

	queueOwner(e, srv)
	var rep processReport
	e.mustJSON(&rep, "process", "--once")
	if rep != (processReport{Embedded: 1, Dispatched: 1, Delivered: 1}) {
		t.Errorf("report = %+v, want 1 embedded and the event delivered", rep)
	}
	e.mustJSON(&rep, "process", "--once")
	if rep != (processReport{}) {
		t.Errorf("report = %+v, want zeros", rep)
	}
}

func TestProcessOnceCountsFailuresAndRetryNow(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newAutoEnv(t, srv.URL, "  auto: false\n")
	queueOwner(e, srv)

	srv.down.Store(true)
	if out := e.mustRun("process", "--once"); out != "processed: 0 embedded, 0 delivered, 1 failed\n" {
		t.Errorf("down: output = %q", out)
	}
	srv.down.Store(false)
	if out := e.mustRun("process", "--once"); out != "processed: 0 embedded, 0 delivered, 0 failed\n" {
		t.Errorf("waiting: output = %q, want the retry not yet due", out)
	}
	if out := e.mustRun("process", "--once", "--retry-now"); out != "processed: 1 embedded, 0 delivered, 0 failed\n" {
		t.Errorf("retry now: output = %q", out)
	}
}

func TestAutoModeEmbedsBeforeCommand(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newAutoEnv(t, srv.URL, "  auto: true\n")
	queueOwner(e, srv)

	var v struct {
		Hits []struct {
			ID string `json:"id"`
		} `json:"hits"`
	}
	e.mustJSON(&v, "search", "migrations")
	if len(v.Hits) != 1 || v.Hits[0].ID != "D-1" {
		t.Errorf("hits = %+v, want D-1 without a process run", v.Hits)
	}
	if got := e.inboxLen(); got != 0 {
		t.Errorf("inbox = %d, want empty", got)
	}

	off := newAutoEnv(t, srv.URL, "  auto: false\n")
	queueOwner(off, srv)
	if _, err := off.run("search", "migrations"); err == nil {
		t.Error("auto off: search found a document that was never embedded")
	}
	if got := off.inboxLen(); got != 1 {
		t.Errorf("auto off: inbox = %d, want the owner still queued", got)
	}
}

func TestAutoModeWarnsAndContinues(t *testing.T) {
	t.Parallel()
	t.Run("failure", func(t *testing.T) {
		t.Parallel()
		srv := newEmbedServer(t)
		e := newAutoEnv(t, srv.URL, "  auto: true\n")
		e.mustRun("initiative", "create", "Alpha")
		queueOwner(e, srv)
		srv.down.Store(true)
		queued := e.inboxLen()

		out := e.mustRun("initiative", "list")
		if !strings.Contains(out, "Alpha") {
			t.Errorf("output = %q, want the initiatives", out)
		}
		if got := e.stderr(); !strings.Contains(got, "indexing failed") {
			t.Errorf("stderr = %q, want the processor's warning", got)
		}
		if got := e.inboxLen(); got != queued {
			t.Errorf("inbox = %d, want the %d failed owners kept", got, queued)
		}
	})

	t.Run("pass error", func(t *testing.T) {
		t.Parallel()
		srv := newEmbedServer(t)
		e := newAutoEnv(t, srv.URL, "  auto: true\n")
		a, err := openApp(context.Background(), e.rt, globalFlags(t, e.rt))
		if err != nil {
			t.Fatal(err)
		}
		if err := a.local.st.Close(); err != nil {
			t.Fatal(err)
		}
		a.autoProcess(context.Background())
		if got := e.stderr(); !strings.HasPrefix(got, "warning: processing queued work: ") {
			t.Errorf("stderr = %q, want the pass warning", got)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		t.Parallel()
		release := make(chan struct{})
		var once sync.Once
		blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		t.Cleanup(func() {
			once.Do(func() { close(release) })
			blocked.Close()
		})
		live := newEmbedServer(t)
		e := newAutoEnv(t, live.URL, "  auto: false\n")
		e.mustRun("initiative", "create", "Alpha")
		queueOwner(e, live)

		e.setProject(fmt.Sprintf("embeddings:\n  provider: ollama\n  ollama:\n    base_url: %q\nprocessor:\n  auto: true\n  auto_timeout: 50ms\n", blocked.URL))
		out := e.mustRun("initiative", "list")
		if !strings.Contains(out, "Alpha") {
			t.Errorf("output = %q, want the initiatives", out)
		}
		if want := "warning: stopped processing queued work after 50ms; the rest stays queued\n"; !strings.Contains(e.stderr(), want) {
			t.Errorf("stderr = %q, want it to contain %q", e.stderr(), want)
		}
	})
}

func TestProcessAndMCPSkipAuto(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newAutoEnv(t, srv.URL, "  auto: true\n")
	queueOwner(e, srv)
	before := srv.requests.Load()

	_, _ = e.run("mcp")
	if got := e.inboxLen(); got != 1 {
		t.Errorf("after mcp: inbox = %d, want the owner still queued", got)
	}
	if got := srv.requests.Load(); got != before {
		t.Errorf("mcp made %d embedding request(s), want none", got-before)
	}

	if out := e.mustRun("process", "--once"); out != "processed: 1 embedded, 1 delivered, 0 failed\n" {
		t.Errorf("process --once: output = %q, want the one pass to be its own", out)
	}
}

// signalWriter closes first when it receives its first write.
type signalWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	first chan struct{}
	once  sync.Once
}

func (w *signalWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	w.mu.Unlock()
	w.once.Do(func() { close(w.first) })
	return n, err
}

func (w *signalWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestProcessBackgroundStopsOnInterrupt(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newAutoEnv(t, srv.URL, "  auto: false\n  interval: 1m\n")
	queueOwner(e, srv)

	out := &signalWriter{first: make(chan struct{})}
	e.rt.Out = out
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Execute(ctx, e.rt, []string{"process"}) }()

	<-out.first
	cancel()
	if err := <-done; !errors.Is(err, errs.ErrInterrupted) {
		t.Errorf("err = %v, want ErrInterrupted", err)
	}
	if got := out.String(); got != "processed: 1 embedded, 0 delivered, 0 failed\n" {
		t.Errorf("output = %q, want the first pass's line", got)
	}
}

func TestProcessStatusEmpty(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	want := "deliveries: 0 queued, 0 failed\nindex: 0 queued, 0 failed\n"
	if out := e.mustRun("process", "status"); out != want {
		t.Errorf("output = %q, want %q", out, want)
	}
	var st processStatus
	e.mustJSON(&st, "process", "status")
	if st.Failed == nil || len(st.Failed) != 0 || st.QueuedDeliveries+st.FailedDeliveries+st.QueuedIndex+st.FailedIndex != 0 {
		t.Errorf("status = %+v, want zero counts and an empty failed list", st)
	}
	if out := e.mustRun("process", "status", "--json"); !strings.Contains(out, `"failed":[]`) {
		t.Errorf("json = %q, want an empty failed array", out)
	}
}

// failFixtures records a failed delivery and a failed index item, with the given next attempts.
func failFixtures(t *testing.T, e *planEnv, deliveryNext, indexNext time.Time) {
	t.Helper()
	e.mustRun("doc", "create", "Notes", "--kind", "reference", "--body", "text")
	ctx := context.Background()
	a, err := openApp(ctx, e.rt, globalFlags(t, e.rt))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	pid := a.local.project.Project.ID
	ev := event.Event{
		ProjectID: pid, Type: event.TaskCreated, Version: event.Version(event.TaskCreated),
		Kind: domain.KindTask, ResourceID: 5, Payload: json.RawMessage(`{}`),
	}
	if err := a.local.st.AppendEvent(ctx, &ev); err != nil {
		t.Fatal(err)
	}
	if err := a.local.st.CreateDeliveries(ctx, []event.Delivery{{EventID: ev.ID, Consumer: "webhook", NextAttemptAt: time.Now().UTC().Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	rows, err := a.local.st.ClaimDeliveries(ctx, event.ClaimOptions{ProjectID: pid, Consumers: []string{"webhook"}, Now: time.Now().UTC(), Lease: time.Minute})
	if err != nil || len(rows) != 1 {
		t.Fatalf("claim = %v, %v", rows, err)
	}
	if err := a.local.st.FailDelivery(ctx, rows[0].ID, "connection refused", deliveryNext); err != nil {
		t.Fatal(err)
	}
	owner := store.Owner{Kind: domain.KindDocument, ID: 1}
	if err := a.local.st.EnqueueIndex(ctx, pid, owner, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	items, err := a.local.st.ClaimIndexItems(ctx, store.ClaimIndexOptions{ProjectID: pid, Now: time.Now().UTC(), Lease: time.Minute})
	if err != nil || len(items) != 1 {
		t.Fatalf("claim index = %v, %v", items, err)
	}
	if err := a.local.st.FailIndexItem(ctx, items[0].ID, "embedder down", indexNext); err != nil {
		t.Fatal(err)
	}
}

func TestProcessStatusListsFailures(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	past := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	future := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	failFixtures(t, e, past, future)

	out := e.mustRun("process", "status")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 4 || lines[0] != "deliveries: 1 queued, 1 failed" || lines[1] != "index: 1 queued, 1 failed" {
		t.Fatalf("output = %q, want the counts and two item lines", out)
	}
	delivery := fmt.Sprintf("delivery 1 webhook task.created T-5: attempt 1, next try %s: connection refused", past.Local().Format(time.TimeOnly))
	index := fmt.Sprintf("index D-1: attempt 1, next try %s (waiting): embedder down", future.Local().Format(time.TimeOnly))
	if !slices.Contains(lines[2:], delivery) || !slices.Contains(lines[2:], index) {
		t.Errorf("item lines = %q, want %q and %q", lines[2:], delivery, index)
	}
	if strings.Contains(delivery, "waiting") {
		t.Error("a delivery that is due says waiting")
	}

	var st processStatus
	e.mustJSON(&st, "process", "status")
	if st.QueuedDeliveries != 1 || st.FailedDeliveries != 1 || st.QueuedIndex != 1 || st.FailedIndex != 1 || len(st.Failed) != 2 {
		t.Fatalf("status = %+v", st)
	}
	byKind := map[string]failedItem{}
	for _, f := range st.Failed {
		byKind[f.Kind] = f
	}
	d, i := byKind["delivery"], byKind["index"]
	if d.ID != 1 || d.Consumer != "webhook" || d.Type != "task.created" || d.Resource != "T-5" || d.Attempts != 1 || d.Error != "connection refused" || !d.NextAttempt.Equal(past) {
		t.Errorf("delivery = %+v", d)
	}
	if i.Resource != "D-1" || i.Attempts != 1 || i.Error != "embedder down" || !i.NextAttempt.Equal(future) || i.Consumer != "" {
		t.Errorf("index = %+v", i)
	}
}

func TestAutoModeWarnsOfFailedItems(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newAutoEnv(t, srv.URL, "  auto: true\n")
	e.mustRun("initiative", "create", "Alpha")
	queueOwner(e, srv)
	srv.down.Store(true)

	if _, err := e.run("initiative", "list"); err != nil {
		t.Fatalf("a failed item failed the command: %v", err)
	}
	want := fmt.Sprintf("warning: 1 queued item(s) failed; run %q\n", names.Binary+" process status")
	if got := e.stderr(); strings.Count(got, want) != 1 {
		t.Errorf("stderr = %q, want %q once", got, want)
	}

	if _, err := e.run("initiative", "list"); err != nil {
		t.Fatal(err)
	}
	if got := e.stderr(); strings.Contains(got, "queued item(s) failed") {
		t.Errorf("second command: stderr = %q, want no new failure warning before the next attempt", got)
	}
}

func TestRetryNowRetriesWaitingItems(t *testing.T) {
	t.Parallel()
	srv := newEmbedServer(t)
	e := newAutoEnv(t, srv.URL, "  auto: false\n")
	queueOwner(e, srv)
	srv.down.Store(true)
	if out := e.mustRun("process", "--once"); out != "processed: 0 embedded, 0 delivered, 1 failed\n" {
		t.Fatalf("failing pass: output = %q", out)
	}
	srv.down.Store(false)
	if out := e.mustRun("process", "--once"); out != "processed: 0 embedded, 0 delivered, 0 failed\n" {
		t.Errorf("before the wait: output = %q, want no retry", out)
	}
	if out := e.mustRun("process", "--once", "--retry-now"); out != "processed: 1 embedded, 0 delivered, 0 failed\n" {
		t.Errorf("retry now: output = %q, want the retried item counted", out)
	}
	if got := e.inboxLen(); got != 0 {
		t.Errorf("inbox = %d, want empty", got)
	}
}

type recordingNotifier struct {
	mu   sync.Mutex
	seen []event.Type
}

func (r *recordingNotifier) Name() string        { return "recorder" }
func (r *recordingNotifier) Types() []event.Type { return nil }

func (r *recordingNotifier) Notify(_ context.Context, e event.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, e.Type)
	return nil
}

func (r *recordingNotifier) Seen() []event.Type {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

func TestProcessDeliversToNotifiers(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	rec := &recordingNotifier{}
	b := newBuilder(e.rt)
	b.notifiers = []notifier.Notifier{rec}
	run := func(args ...string) {
		t.Helper()
		if err := b.execute(t.Context(), args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}

	run("process", "--once")
	run("initiative", "create", "Alpha")
	run("process", "--once")

	if got := rec.Seen(); !slices.Contains(got, event.InitiativeCreated) {
		t.Errorf("notifier saw %v, want %s", got, event.InitiativeCreated)
	}
}

func TestWireAppRegistersWebhooks(t *testing.T) {
	t.Parallel()
	e := newPlanEnv(t)
	e.rt.Environ = []string{"HOOK_SECRET=ignored", "HOOK_SECRET=s3cret"}
	var (
		mu    sync.Mutex
		types []string
		sigOK = true
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		types = append(types, r.Header.Get("X-Ralph-Event"))
		ts := r.Header.Get("X-Ralph-Timestamp")
		sigOK = sigOK && r.Header.Get("X-Ralph-Signature") == webhook.Sign([]byte("s3cret"), ts, body)
	}))
	t.Cleanup(srv.Close)
	b := newBuilder(e.rt)
	b.sender = webhook.NewSender()
	run := func(args ...string) {
		t.Helper()
		if err := b.execute(t.Context(), args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}

	run("initiative", "create", "Alpha")
	run("milestone", "create", "I-1", "First")
	run("process", "--once")
	a, err := openApp(t.Context(), e.rt, globalFlags(t, e.rt))
	if err != nil {
		t.Fatal(err)
	}
	sub := webhook.Subscription{
		ProjectID: a.local.project.Project.ID, Name: "alerts", URL: srv.URL, SecretEnv: "HOOK_SECRET",
		EventTypes: []event.Type{event.TaskCreated}, Active: true,
	}
	if err := a.local.st.CreateWebhook(t.Context(), &sub); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	run("task", "create", "M-1", "Work", "--description", "d", "--criteria", "c")
	run("process", "--once")

	mu.Lock()
	defer mu.Unlock()
	if len(types) != 1 || types[0] != string(event.TaskCreated) || !sigOK {
		t.Errorf("received %v (signatures ok: %v), want one %s", types, sigOK, event.TaskCreated)
	}
}
