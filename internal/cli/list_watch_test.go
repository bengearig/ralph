package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
)

// expectLine asserts the next line equals the compact JSON of the plain --json command.
func expectLine(t *testing.T, e *planEnv, w *runningWatch, plain ...string) {
	t.Helper()
	want := compactOf(t, e.mustRun(withArgs(plain, "--json")...))
	if got := w.next(); got != want+"\n" {
		t.Fatalf("line = %q, want %q", got, want+"\n")
	}
}

// expectQuiet asserts that two ticks produce no output.
func expectQuiet(t *testing.T, w *runningWatch) {
	t.Helper()
	w.poll()
	w.poll()
	select {
	case got := <-w.out.writes:
		t.Fatalf("unchanged poll wrote %q", got)
	default:
	}
}

func stopWatch(t *testing.T, w *runningWatch) {
	t.Helper()
	if err := w.stop(); !errors.Is(err, errs.ErrInterrupted) {
		t.Errorf("err = %v, want ErrInterrupted", err)
	}
}

func TestTaskListWatch(t *testing.T) {
	t.Parallel()
	list := []string{"task", "list"}
	t.Run("changes", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		w := startWatch(t, e, nil, withArgs(list, "--watch")...)
		expectLine(t, e, w, list...)

		e.mustRun("task", "status", "T-1", "IN_PROGRESS")
		w.poll()
		expectLine(t, e, w, list...)

		e.mustRun("task", "create", "M-1", "Second", "--description", "d", "--criteria", "c")
		w.poll()
		expectLine(t, e, w, list...)

		expectQuiet(t, w)
		stopWatch(t, w)
	})
	t.Run("task leaves the filter", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		filtered := withArgs(list, "--status", "TODO")
		w := startWatch(t, e, nil, withArgs(filtered, "--watch")...)
		expectLine(t, e, w, filtered...)
		e.mustRun("task", "status", "T-1", "IN_PROGRESS")
		w.poll()
		if got := w.next(); got != "[]\n" {
			t.Fatalf("line = %q, want []", got)
		}
		stopWatch(t, w)
	})
	t.Run("status filter", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		filtered := withArgs(list, "--status", "BLOCKED")
		w := startWatch(t, e, nil, withArgs(filtered, "--watch")...)
		if got := w.next(); got != "[]\n" {
			t.Fatalf("line = %q, want []", got)
		}
		setStatus(e, "BLOCKED")
		w.poll()
		expectLine(t, e, w, filtered...)
		stopWatch(t, w)
	})
}

func TestMilestoneListWatch(t *testing.T) {
	t.Parallel()
	list := []string{"milestone", "list"}
	t.Run("changes", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		w := startWatch(t, e, nil, withArgs(list, "--watch")...)
		expectLine(t, e, w, list...)
		e.mustRun("milestone", "create", "I-1", "Second")
		w.poll()
		expectLine(t, e, w, list...)
		expectQuiet(t, w)
		stopWatch(t, w)
	})
	t.Run("initiative filter", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		filtered := withArgs(list, "--initiative", "I-1")
		w := startWatch(t, e, nil, withArgs(filtered, "--watch")...)
		expectLine(t, e, w, filtered...)
		setStatus(e, "IN_PROGRESS")
		w.poll()
		expectLine(t, e, w, filtered...)
		stopWatch(t, w)
	})
	t.Run("archived", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		w := startWatch(t, e, nil, withArgs(list, "--archived", "--watch")...)
		expectLine(t, e, w, withArgs(list, "--archived")...)
		stopWatch(t, w)
	})
}

func TestInitiativeListWatch(t *testing.T) {
	t.Parallel()
	list := []string{"initiative", "list"}
	t.Run("changes", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		w := startWatch(t, e, nil, withArgs(list, "--watch")...)
		expectLine(t, e, w, list...)
		e.mustRun("initiative", "create", "Second", "--brief", "b")
		w.poll()
		expectLine(t, e, w, list...)
		expectQuiet(t, w)
		stopWatch(t, w)
	})
	t.Run("archived", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		e.mustRun("initiative", "create", "Second", "--brief", "b")
		w := startWatch(t, e, nil, withArgs(list, "--archived", "--watch")...)
		expectLine(t, e, w, withArgs(list, "--archived")...)
		e.mustRun("initiative", "archive", "I-2", "--promote", "none")
		w.poll()
		expectLine(t, e, w, withArgs(list, "--archived")...)
		stopWatch(t, w)
	})
}

func TestStatusWatch(t *testing.T) {
	t.Parallel()
	t.Run("task counts", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		w := startWatch(t, e, nil, "status", "--watch")
		expectLine(t, e, w, "status")
		setStatus(e, "IN_PROGRESS")
		w.poll()
		expectLine(t, e, w, "status")
		expectQuiet(t, w)
		stopWatch(t, w)
	})
	t.Run("initiative filter", func(t *testing.T) {
		t.Parallel()
		e := newWatchEnv(t)
		filtered := []string{"status", "--initiative", "I-1"}
		w := startWatch(t, e, nil, withArgs(filtered, "--watch")...)
		expectLine(t, e, w, filtered...)
		setStatus(e, "IN_PROGRESS")
		w.poll()
		expectLine(t, e, w, filtered...)
		stopWatch(t, w)
	})
}

func TestListWatchTerminal(t *testing.T) {
	t.Parallel()
	e := newWatchEnv(t)
	w := startWatch(t, e, func(rt *Runtime) {
		rt.OutIsTerminal = true
		rt.OutSize = func() (int, int, bool) { return 100, 40, true }
	}, "task", "list", "--watch")
	w.waitFor("\x1b[H")
	if strings.Contains(w.out.String(), "\x1b[7m") {
		t.Errorf("first draw highlighted: %q", w.out.String())
	}
	e.mustRun("task", "status", "T-1", "IN_PROGRESS")
	w.poll()
	w.waitFor("\x1b[7m")
	stopWatch(t, w)
}

func TestListWatchNoLongerExists(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		args []string
		kind string
		id   string
	}{
		"task list":      {[]string{"task", "list", "--milestone", "M-1"}, "milestone", "M-1"},
		"milestone list": {[]string{"milestone", "list", "--initiative", "I-1"}, "initiative", "I-1"},
		"status":         {[]string{"status", "--initiative", "I-1"}, "initiative", "I-1"},
	} {
		args, id := tc.args, tc.id
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newWatchEnv(t)
			w := startWatch(t, e, nil, withArgs(args, "--watch")...)
			w.next()
			e.mustRun(tc.kind, "delete", id, "--force", "--yes")
			w.poll()
			err := w.wait()
			if err == nil || err.Error() != id+" no longer exists" {
				t.Errorf("err = %v, want %q", err, id+" no longer exists")
			}
		})
	}
}

func TestListWatchFlagErrors(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{
		"interval without watch": {"task", "list", "--interval", "2s"},
		"interval too small":     {"task", "list", "--watch", "--interval", "50ms"},
		"status interval":        {"status", "--interval", "2s"},
		"milestone small":        {"milestone", "list", "--watch", "--interval", "50ms"},
		"initiative interval":    {"initiative", "list", "--interval", "2s"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newWatchEnv(t)
			w := startWatch(t, e, nil, args...)
			err := w.wait()
			if !errors.Is(err, domain.ErrInvalid) || errors.Is(err, errs.ErrInterrupted) {
				t.Errorf("err = %v, want a plain invalid-input error", err)
			}
			if got := w.out.String(); got != "" {
				t.Errorf("output = %q", got)
			}
		})
	}
	for name, args := range map[string][]string{
		"invalid status":       {"task", "list", "--status", "NOPE", "--watch"},
		"unknown task filter":  {"task", "list", "--milestone", "M-99", "--watch"},
		"malformed initiative": {"milestone", "list", "--initiative", "nope", "--watch"},
		"malformed status id":  {"status", "--initiative", "nope", "--watch"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newWatchEnv(t)
			w := startWatch(t, e, nil, args...)
			err := w.wait()
			if err == nil || errors.Is(err, errs.ErrInterrupted) {
				t.Errorf("err = %v, want a plain error", err)
			}
			if got := w.out.String(); got != "" {
				t.Errorf("output = %q", got)
			}
		})
	}
}

func TestListWatchInterrupted(t *testing.T) {
	t.Parallel()
	e := newWatchEnv(t)
	w := startWatch(t, e, nil, "task", "list", "--watch")
	w.next()
	stopWatch(t, w)
}
