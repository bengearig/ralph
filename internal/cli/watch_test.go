package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
	"github.com/bengearig/ralph/internal/watch"
)

const waitLimit = 30 * time.Second

// lineWriter records writes and signals a channel for every one.
type lineWriter struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	writes chan string
}

func newLineWriter() *lineWriter { return &lineWriter{writes: make(chan string, 256)} }

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.buf.Write(p)
	w.mu.Unlock()
	w.writes <- string(p)
	return len(p), nil
}

func (w *lineWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

type chanTicker struct{ c chan time.Time }

func (t chanTicker) C() <-chan time.Time { return t.c }
func (chanTicker) Stop()                 {}

// chanClock hands out one unbuffered ticker per period, so a send completes
// only once the engine has received it.
type chanClock struct {
	now     time.Time
	tickers map[time.Duration]chanTicker
}

func newChanClock() *chanClock {
	return &chanClock{
		now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		tickers: map[time.Duration]chanTicker{
			watch.DefaultInterval: {make(chan time.Time)},
			watch.TickPeriod:      {make(chan time.Time)},
		},
	}
}

func (c *chanClock) Now() time.Time { return c.now }

func (c *chanClock) NewTicker(d time.Duration) watch.Ticker { return c.tickers[d] }

// runningWatch is a show command watching in the background.
type runningWatch struct {
	t      *testing.T
	out    *lineWriter
	clock  *chanClock
	cancel context.CancelFunc
	done   chan error
}

func startWatch(t *testing.T, e *planEnv, mod func(*Runtime), args ...string) *runningWatch {
	t.Helper()
	rt := e.rt
	w := &runningWatch{t: t, out: newLineWriter(), clock: newChanClock(), done: make(chan error, 1)}
	rt.Out = w.out
	if mod != nil {
		mod(&rt)
	}
	b := newBuilder(rt)
	b.watchClock = w.clock
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	t.Cleanup(cancel)
	go func() { w.done <- b.execute(ctx, args) }()
	return w
}

// next returns the next write, failing when the watch ends or nothing arrives.
func (w *runningWatch) next() string {
	w.t.Helper()
	select {
	case s := <-w.out.writes:
		return s
	case err := <-w.done:
		w.t.Fatalf("watch ended early: %v", err)
	case <-time.After(waitLimit):
		w.t.Fatal("timed out waiting for output")
	}
	return ""
}

// waitFor reads writes until the output contains want.
func (w *runningWatch) waitFor(want string) {
	w.t.Helper()
	for !strings.Contains(w.out.String(), want) {
		w.next()
	}
}

// poll fires one poll tick; it returns once the engine has taken the tick.
func (w *runningWatch) poll() {
	w.t.Helper()
	select {
	case w.clock.tickers[watch.DefaultInterval].c <- w.clock.now:
	case err := <-w.done:
		w.t.Fatalf("watch ended: %v", err)
	case <-time.After(waitLimit):
		w.t.Fatal("timed out firing a tick")
	}
}

func (w *runningWatch) wait() error {
	w.t.Helper()
	select {
	case err := <-w.done:
		return err
	case <-time.After(waitLimit):
		w.t.Fatal("timed out waiting for the watch to end")
	}
	return nil
}

func (w *runningWatch) stop() error {
	w.cancel()
	return w.wait()
}

func compactOf(t *testing.T, s string) string {
	t.Helper()
	var b bytes.Buffer
	if err := json.Compact(&b, []byte(s)); err != nil {
		t.Fatalf("compact %q: %v", s, err)
	}
	return b.String()
}

// newWatchEnv is a project with I-1, M-1 and T-1 in TODO.
func newWatchEnv(t *testing.T) *planEnv {
	t.Helper()
	e := newTaskEnv(t)
	e.mustRun("task", "create", "M-1", "First", "--description", "d", "--criteria", "c")
	e.mustRun("task", "status", "T-1", "TODO")
	return e
}

func setStatus(e *planEnv, status string) {
	e.t.Helper()
	switch status {
	case "IN_PROGRESS":
		e.mustRun("task", "status", "T-1", "IN_PROGRESS")
	case "DONE":
		e.mustRun("task", "status", "T-1", "IN_PROGRESS")
		e.mustRun("task", "status", "T-1", "DONE")
	case "CANCELLED":
		e.mustRun("task", "status", "T-1", "CANCELLED")
	case "BLOCKED":
		e.mustRun("task", "status", "T-1", "IN_PROGRESS")
		e.mustRun("task", "status", "T-1", "BLOCKED", "--reason", "stuck")
	default:
		e.t.Fatalf("unknown status %s", status)
	}
}

var showCommands = []struct {
	name string
	show []string
}{
	{"initiative", []string{"initiative", "show", "I-1"}},
	{"milestone", []string{"milestone", "show", "M-1"}},
	{"task", []string{"task", "show", "T-1"}},
}

func withArgs(base []string, more ...string) []string {
	return append(append([]string{}, base...), more...)
}

func testShowWatchJSONLines(t *testing.T, show []string) {
	e := newWatchEnv(t)
	first := compactOf(t, e.mustRun(withArgs(show, "--json")...))

	w := startWatch(t, e, nil, withArgs(show, "--watch")...)
	if got := w.next(); got != first+"\n" {
		t.Fatalf("first line = %q, want %q", got, first+"\n")
	}

	e.mustRun("task", "status", "T-1", "IN_PROGRESS")
	second := compactOf(t, e.mustRun(withArgs(show, "--json")...))
	w.poll()
	if got := w.next(); got != second+"\n" {
		t.Fatalf("second line = %q, want %q", got, second+"\n")
	}

	// The second tick is taken only after the first poll has finished.
	w.poll()
	w.poll()
	select {
	case got := <-w.out.writes:
		t.Fatalf("unchanged poll wrote %q", got)
	default:
	}

	if err := w.stop(); !errors.Is(err, errs.ErrInterrupted) {
		t.Errorf("err = %v, want ErrInterrupted", err)
	}
}

func TestInitiativeShowWatchJSONLines(t *testing.T) {
	t.Parallel()

	testShowWatchJSONLines(t, showCommands[0].show)
}

func TestMilestoneShowWatchJSONLines(t *testing.T) {
	t.Parallel()

	testShowWatchJSONLines(t, showCommands[1].show)
}

func TestTaskShowWatchJSONLines(t *testing.T) {
	t.Parallel()

	testShowWatchJSONLines(t, showCommands[2].show)
}

func TestTaskShowWatchUntilDone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status string
		stuck  bool
	}{{"DONE", false}, {"CANCELLED", false}, {"BLOCKED", true}} {
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()
			e := newWatchEnv(t)
			setStatus(e, tc.status)
			final := compactOf(t, e.mustRun("task", "show", "T-1", "--json"))

			w := startWatch(t, e, nil, "task", "show", "T-1", "--watch", "--until-done")
			if got := w.next(); got != final+"\n" {
				t.Errorf("line = %q, want %q", got, final+"\n")
			}
			err := w.wait()
			if tc.stuck != errors.Is(err, errs.ErrNeedsHuman) || (!tc.stuck && err != nil) {
				t.Errorf("err = %v, want stuck=%v", err, tc.stuck)
			}

			w = startWatch(t, e, nil, "task", "show", "T-1", "--watch")
			w.next()
			w.poll()
			w.poll()
			if err := w.stop(); !errors.Is(err, errs.ErrInterrupted) {
				t.Errorf("without --until-done err = %v, want ErrInterrupted", err)
			}
		})
	}
}

func TestMilestoneShowWatchUntilDone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status string
		stuck  bool
	}{{"DONE", false}, {"BLOCKED", true}} {
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()
			e := newWatchEnv(t)
			setStatus(e, tc.status)

			w := startWatch(t, e, nil, "milestone", "show", "M-1", "--watch", "--until-done")
			w.next()
			err := w.wait()
			if tc.stuck != errors.Is(err, errs.ErrNeedsHuman) || (!tc.stuck && err != nil) {
				t.Errorf("err = %v, want stuck=%v", err, tc.stuck)
			}
		})
	}
}

func TestInitiativeShowWatchUntilDone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status string
		stuck  bool
	}{{"DONE", false}, {"BLOCKED", true}} {
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()
			e := newWatchEnv(t)
			setStatus(e, tc.status)

			w := startWatch(t, e, nil, "initiative", "show", "I-1", "--watch", "--until-done")
			w.next()
			err := w.wait()
			if tc.stuck != errors.Is(err, errs.ErrNeedsHuman) || (!tc.stuck && err != nil) {
				t.Errorf("err = %v, want stuck=%v", err, tc.stuck)
			}
		})
	}

	t.Run("unfinished keeps polling", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		e.mustRun("milestone", "create", "I-1", "Other")
		setStatus(e, "DONE")
		w := startWatch(t, e, nil, "initiative", "show", "I-1", "--watch", "--until-done")
		w.next()
		w.poll()
		w.poll()
		if err := w.stop(); !errors.Is(err, errs.ErrInterrupted) {
			t.Errorf("err = %v, want ErrInterrupted", err)
		}
	})
}

func TestShowStates(t *testing.T) {
	t.Parallel()
	ms := func(statuses ...string) []service.MilestoneView {
		out := make([]service.MilestoneView, len(statuses))
		for i, s := range statuses {
			out[i] = service.MilestoneView{Status: s}
		}
		return out
	}
	initiative := func(blocked int, statuses ...string) initiativeDetail {
		return initiativeDetail{Status: service.InitiativeStatus{TaskCounts: map[string]int{"BLOCKED": blocked}, Milestones: ms(statuses...)}}
	}
	for name, tc := range map[string]struct{ got, want watch.State }{
		"initiative none":        {initiativeState(initiative(0)), watch.NotDone},
		"initiative done":        {initiativeState(initiative(0, "DONE", "CANCELLED")), watch.Done},
		"initiative cancelled":   {initiativeState(initiative(0, "CANCELLED")), watch.NotDone},
		"initiative open":        {initiativeState(initiative(0, "DONE", "IN_PROGRESS")), watch.NotDone},
		"initiative blocked":     {initiativeState(initiative(1, "DONE")), watch.Stuck},
		"milestone done":         {milestoneState(milestoneDetail{MilestoneView: service.MilestoneView{Status: "DONE"}}), watch.Done},
		"milestone cancelled":    {milestoneState(milestoneDetail{MilestoneView: service.MilestoneView{Status: "CANCELLED"}}), watch.NotDone},
		"milestone blocked":      {milestoneState(milestoneDetail{MilestoneView: service.MilestoneView{Status: "BLOCKED"}}), watch.Stuck},
		"milestone blocked task": {milestoneState(milestoneDetail{MilestoneView: service.MilestoneView{Status: "DONE"}, Tasks: []service.TaskView{{Status: "BLOCKED"}}}), watch.Stuck},
		"milestone in progress":  {milestoneState(milestoneDetail{MilestoneView: service.MilestoneView{Status: "IN_PROGRESS"}}), watch.NotDone},
		"task proposed":          {taskState(service.TaskView{Status: "PROPOSED"}), watch.NotDone},
		"task done":              {taskState(service.TaskView{Status: "DONE"}), watch.Done},
		"task blocked":           {taskState(service.TaskView{Status: "BLOCKED"}), watch.Stuck},
		"task cancelled":         {taskState(service.TaskView{Status: "CANCELLED"}), watch.Done},
		"task in progress":       {taskState(service.TaskView{Status: "IN_PROGRESS"}), watch.NotDone},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: state = %v, want %v", name, tc.got, tc.want)
		}
	}
}

func TestShowWatchNoLongerExists(t *testing.T) {
	t.Parallel()
	for _, tc := range showCommands {
		id := tc.show[2]
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newWatchEnv(t)
			w := startWatch(t, e, nil, withArgs(tc.show, "--watch")...)
			w.next()
			e.mustRun(tc.name, "delete", id, "--force", "--yes")
			w.poll()
			err := w.wait()
			if err == nil || err.Error() != id+" no longer exists" {
				t.Errorf("err = %v, want %q", err, id+" no longer exists")
			}
		})
		t.Run(tc.name+" missing at start", func(t *testing.T) {
			t.Parallel()
			e := newWatchEnv(t)
			missing := withArgs(tc.show[:2], strings.Replace(id, "1", "9", 1))
			_, plain := e.run(missing...)
			w := startWatch(t, e, nil, withArgs(missing, "--watch")...)
			err := w.wait()
			if !errors.Is(err, store.ErrNotFound) || plain == nil || err.Error() != plain.Error() {
				t.Errorf("err = %v, want the plain command's %v", err, plain)
			}
			if got := w.out.String(); got != "" {
				t.Errorf("output = %q", got)
			}
		})
	}
}

func TestShowWatchFlagErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range showCommands {
		for name, extra := range map[string][]string{
			"interval without watch":   {"--interval", "2s"},
			"until-done without watch": {"--until-done"},
			"interval too small":       {"--watch", "--interval", "50ms"},
		} {
			t.Run(tc.name+" "+name, func(t *testing.T) {
				t.Parallel()
				e := newWatchEnv(t)
				w := startWatch(t, e, nil, withArgs(tc.show, extra...)...)
				err := w.wait()
				if !errors.Is(err, domain.ErrInvalid) || errors.Is(err, errs.ErrNeedsHuman) || errors.Is(err, errs.ErrInterrupted) {
					t.Errorf("err = %v, want a plain invalid-input error", err)
				}
				if got := w.out.String(); got != "" {
					t.Errorf("output = %q", got)
				}
			})
		}
		t.Run(tc.name+" malformed id", func(t *testing.T) {
			t.Parallel()
			e := newWatchEnv(t)
			w := startWatch(t, e, nil, tc.name, "show", "nope", "--watch")
			err := w.wait()
			if err == nil || errors.Is(err, errs.ErrNeedsHuman) || errors.Is(err, errs.ErrInterrupted) {
				t.Errorf("err = %v, want a plain error", err)
			}
			if got := w.out.String(); got != "" {
				t.Errorf("output = %q", got)
			}
		})
	}

	e := newWatchEnv(t)
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"interval":   {[]string{"task", "show", "T-1", "--interval", "2s"}, "--interval requires --watch"},
		"until-done": {[]string{"task", "show", "T-1", "--until-done"}, "--until-done requires --watch"},
		"small":      {[]string{"task", "show", "T-1", "--watch", "--interval", "50ms"}, "--interval must be at least 100ms"},
	} {
		if _, err := e.run(tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestShowWatchTerminal(t *testing.T) {
	t.Parallel()
	terminal := func(rt *Runtime) {
		rt.OutIsTerminal = true
		rt.OutSize = func() (int, int, bool) { return 100, 40, true }
	}
	t.Run("redraws in place", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		w := startWatch(t, e, terminal, "task", "show", "T-1", "--watch")
		w.waitFor("\x1b[H")
		if got := w.out.String(); !strings.HasPrefix(got, "\x1b[?25l") || strings.Contains(got, "\x1b[7m") {
			t.Errorf("output = %q", got)
		}
		if err := w.stop(); !errors.Is(err, errs.ErrInterrupted) {
			t.Errorf("err = %v", err)
		}
	})
	for name, tc := range map[string]struct {
		environ []string
		want    string
	}{
		"reverse video": {nil, "\x1b[7m"},
		"bold":          {[]string{"NO_COLOR=1"}, "\x1b[1m"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newWatchEnv(t)
			w := startWatch(t, e, func(rt *Runtime) { terminal(rt); rt.Environ = tc.environ }, "task", "show", "T-1", "--watch")
			w.waitFor("\x1b[H")
			e.mustRun("task", "status", "T-1", "IN_PROGRESS")
			w.poll()
			w.waitFor(tc.want)
			if err := w.stop(); !errors.Is(err, errs.ErrInterrupted) {
				t.Errorf("err = %v", err)
			}
		})
	}
	t.Run("json", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		want := compactOf(t, e.mustRun("task", "show", "T-1", "--json"))
		w := startWatch(t, e, terminal, "task", "show", "T-1", "--watch", "--json")
		if got := w.next(); got != want+"\n" {
			t.Errorf("line = %q, want %q", got, want+"\n")
		}
		if err := w.stop(); !errors.Is(err, errs.ErrInterrupted) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestShowWatchHelp(t *testing.T) {
	t.Parallel()
	root := newBuilder(Runtime{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}).root
	for _, tc := range showCommands {
		cmd, _, err := root.Find(tc.show[:2])
		if err != nil || cmd.Name() != "show" {
			t.Fatalf("%s: find: %v", tc.name, err)
		}
		for _, flag := range []string{"watch", "interval", "until-done"} {
			if cmd.Flags().Lookup(flag) == nil {
				t.Errorf("%s show lacks --%s", tc.name, flag)
			}
		}
		if cmd.Flags().ShorthandLookup("w") == nil {
			t.Errorf("%s show lacks -w", tc.name)
		}
		for _, want := range []string{"Exit codes", "  0 ", "  3 ", "  130 ", "  1 ", "JSON", "terminal"} {
			if !strings.Contains(cmd.Long, want) {
				t.Errorf("%s show Long lacks %q", tc.name, want)
			}
		}
	}
}
