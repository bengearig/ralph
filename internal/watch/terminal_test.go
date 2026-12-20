package watch

import (
	"strings"
	"testing"
	"time"
)

type termHarness struct {
	writes []string
	clock  time.Time
	size   termSize
	r      Renderer
}

func (h *termHarness) Write(p []byte) (int, error) {
	h.writes = append(h.writes, string(p))
	return len(p), nil
}

func (h *termHarness) all() string { return strings.Join(h.writes, "") }
func (h *termHarness) reset()      { h.writes = nil }

func newTermHarness(noColor bool) *termHarness {
	h := &termHarness{clock: time.Date(2026, 1, 2, 14, 3, 7, 0, time.UTC)}
	h.r = NewTerminal(TerminalOptions{
		Out:      h,
		Size:     func() (int, int, bool) { return h.size.width, h.size.height, h.size.ok },
		Interval: time.Second,
		Now:      func() time.Time { return h.clock },
		NoColor:  noColor,
	})
	return h
}

func termSnap(text string) *Snapshot { return &Snapshot{Text: text} }

func mustNil(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestTerminalFirstDraw(t *testing.T) {
	t.Parallel()
	h := newTermHarness(false)
	mustNil(t, h.r.Start())
	if got := h.all(); got != "\x1b[?25l" {
		t.Fatalf("start wrote %q", got)
	}
	h.reset()
	mustNil(t, h.r.Update(nil, termSnap("A\nB\n")))
	if len(h.writes) != 1 {
		t.Fatalf("want one write, got %d", len(h.writes))
	}
	want := "\x1b[H" + "A\x1b[K\n" + "B\x1b[K\n" +
		"\x1b[2mwatching - every 1s - updated 14:03:07 - Ctrl-C to exit\x1b[0m" + "\x1b[J"
	if h.writes[0] != want {
		t.Fatalf("frame %q, want %q", h.writes[0], want)
	}
}

func TestTerminalHighlightsNewLines(t *testing.T) {
	t.Parallel()
	h := newTermHarness(false)
	mustNil(t, h.r.Update(nil, termSnap("T-1  TODO\nT-2  TODO\n")))
	h.reset()
	mustNil(t, h.r.Update(termSnap("T-1  TODO\nT-2  TODO\n"), termSnap("T-1  DONE\nT-2  TODO\n")))
	got := h.all()
	if !strings.Contains(got, "\x1b[7mT-1  DONE\x1b[0m\x1b[K") || strings.Count(got, "\x1b[7m") != 1 {
		t.Fatalf("changed line: %q", got)
	}

	h = newTermHarness(false)
	mustNil(t, h.r.Update(nil, termSnap("A\nB\n")))
	h.reset()
	mustNil(t, h.r.Update(termSnap("A\nB\n"), termSnap("A\nNEW\nB\n")))
	got = h.all()
	if strings.Count(got, "\x1b[7m") != 1 || !strings.Contains(got, "\x1b[7mNEW\x1b[0m") {
		t.Fatalf("moved line: %q", got)
	}

	h = newTermHarness(false)
	mustNil(t, h.r.Update(nil, termSnap("X\nY\n")))
	h.reset()
	mustNil(t, h.r.Update(termSnap("X\nY\n"), termSnap("X\nX\nY\n")))
	if n := strings.Count(h.all(), "\x1b[7m"); n != 1 {
		t.Fatalf("repeat: want 1 highlight, got %d in %q", n, h.all())
	}

	h = newTermHarness(false)
	mustNil(t, h.r.Update(nil, termSnap("A\n")))
	h.reset()
	mustNil(t, h.r.Update(termSnap("A\n"), termSnap("A\n\n  \n")))
	if strings.Contains(h.all(), "\x1b[7m") {
		t.Fatalf("blank highlighted: %q", h.all())
	}

	h = newTermHarness(true)
	mustNil(t, h.r.Update(nil, termSnap("A\n")))
	h.reset()
	mustNil(t, h.r.Update(termSnap("A\n"), termSnap("B\n")))
	got = h.all()
	if !strings.Contains(got, "\x1b[1mB\x1b[0m") || strings.Contains(got, "\x1b[7m") {
		t.Fatalf("no color: %q", got)
	}
}

func TestTerminalHighlightExpires(t *testing.T) {
	t.Parallel()
	h := newTermHarness(false)
	mustNil(t, h.r.Update(nil, termSnap("A\n")))
	mustNil(t, h.r.Update(termSnap("A\n"), termSnap("B\n")))
	h.reset()

	mustNil(t, h.r.Tick(h.clock))
	h.clock = h.clock.Add(2 * time.Second)
	mustNil(t, h.r.Tick(h.clock))
	if len(h.writes) != 0 {
		t.Fatalf("early tick wrote %q", h.all())
	}
	h.clock = h.clock.Add(time.Second)
	mustNil(t, h.r.Tick(h.clock))
	if len(h.writes) != 1 || strings.Contains(h.all(), "\x1b[7m") || !strings.Contains(h.all(), "B\x1b[K") {
		t.Fatalf("expiry tick wrote %q", h.all())
	}
	h.reset()
	mustNil(t, h.r.Tick(h.clock))
	if len(h.writes) != 0 {
		t.Fatalf("idle tick wrote %q", h.all())
	}
	h.size = termSize{80, 24, true}
	mustNil(t, h.r.Tick(h.clock))
	if len(h.writes) != 1 {
		t.Fatalf("size change wrote %q", h.all())
	}
}

func TestTerminalCarriesHighlight(t *testing.T) {
	t.Parallel()
	h := newTermHarness(false)
	mustNil(t, h.r.Update(nil, termSnap("A\n")))
	mustNil(t, h.r.Update(termSnap("A\n"), termSnap("A\nB\n")))
	h.clock = h.clock.Add(2 * time.Second)
	mustNil(t, h.r.Update(termSnap("A\nB\n"), termSnap("A\nB\nC\n")))
	h.reset()
	h.clock = h.clock.Add(time.Second)
	mustNil(t, h.r.Tick(h.clock))
	got := h.all()
	if strings.Contains(got, "\x1b[7mB") || !strings.Contains(got, "\x1b[7mC\x1b[0m") {
		t.Fatalf("B should expire at 3s, C remain: %q", got)
	}
}

func TestTerminalClipsAndCuts(t *testing.T) {
	t.Parallel()
	h := newTermHarness(false)
	h.size = termSize{5, 10, true}
	mustNil(t, h.r.Update(nil, termSnap("abcdefgh\nhéllo wörld\n")))
	got := h.all()
	if !strings.Contains(got, "abcd\x1b[K\n") || !strings.Contains(got, "héll\x1b[K\n") {
		t.Fatalf("clip: %q", got)
	}

	h = newTermHarness(false)
	h.size = termSize{80, 5, true}
	mustNil(t, h.r.Update(nil, termSnap("1\n2\n3\n4\n5\n6\n")))
	got = h.all()
	if !strings.Contains(got, "3\x1b[K\n") || strings.Contains(got, "4\x1b[K") ||
		!strings.Contains(got, "... 3 more lines - every 1s - Ctrl-C to exit") {
		t.Fatalf("cut: %q", got)
	}

	h = newTermHarness(false)
	long := strings.Repeat("x", 500)
	mustNil(t, h.r.Update(nil, termSnap(long+"\n2\n3\n4\n5\n6\n")))
	got = h.all()
	if !strings.Contains(got, long+"\x1b[K\n") || strings.Contains(got, "more lines") {
		t.Fatalf("unknown size: %q", got)
	}
}

func TestTerminalNotice(t *testing.T) {
	t.Parallel()
	h := newTermHarness(false)
	mustNil(t, h.r.Notice("retrying"))
	if len(h.writes) != 0 {
		t.Fatalf("notice before draw wrote %q", h.all())
	}
	mustNil(t, h.r.Update(nil, termSnap("A\n")))
	h.reset()
	mustNil(t, h.r.Notice("retrying"))
	if !strings.Contains(h.all(), "\x1b[2mwatching - every 1s - retrying - Ctrl-C to exit\x1b[0m") {
		t.Fatalf("notice footer: %q", h.all())
	}
	h.reset()
	mustNil(t, h.r.Notice(""))
	if !strings.Contains(h.all(), "watching - every 1s - updated 14:03:07 - Ctrl-C to exit") {
		t.Fatalf("restored footer: %q", h.all())
	}
}

func TestTerminalStopOnce(t *testing.T) {
	t.Parallel()
	h := newTermHarness(false)
	mustNil(t, h.r.Start())
	h.reset()
	mustNil(t, h.r.Stop())
	if h.all() != "\x1b[?25h\n" {
		t.Fatalf("stop wrote %q", h.all())
	}
	h.reset()
	mustNil(t, h.r.Stop())
	if len(h.writes) != 0 {
		t.Fatalf("second stop wrote %q", h.all())
	}
}
