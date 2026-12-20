package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/errs"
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
	if out := e.mustRun("process", "--once"); out != "processed: 1 embedded, 0 delivered, 0 failed\n" {
		t.Errorf("output = %q, want 1 embedded", out)
	}
	if got := e.inboxLen(); got != 0 {
		t.Errorf("inbox = %d, want empty", got)
	}

	queueOwner(e, srv)
	var rep processReport
	e.mustJSON(&rep, "process", "--once")
	if rep != (processReport{Embedded: 1}) {
		t.Errorf("report = %+v, want 1 embedded", rep)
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
		if err := a.st.Close(); err != nil {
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

	if out := e.mustRun("process", "--once"); out != "processed: 1 embedded, 0 delivered, 0 failed\n" {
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
