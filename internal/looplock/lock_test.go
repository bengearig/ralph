package looplock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/names"
)

func TestLockReleasedForNextHolder(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "loop.lock")
	a, err := Acquire(p, "first")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Release(); err != nil {
		t.Fatal(err)
	}
	b, err := Acquire(p, "second")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireContended(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "loop.lock")
	a, err := Acquire(p, "milestone M-1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Release() }()
	_, err = Acquire(p, "second")
	if runtimeNoLock() {
		t.Skip("locking is a no-op on this platform")
	}
	if !errors.Is(err, ErrLoopRunning) {
		t.Fatalf("err = %v, want ErrLoopRunning", err)
	}
	for _, want := range []string{fmt.Sprintf("pid %d", os.Getpid()), "milestone M-1"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to contain %q", err, want)
		}
	}
	if !strings.Contains(ErrLoopRunning.Error(), names.Binary) {
		t.Errorf("ErrLoopRunning = %q, want the binary name", ErrLoopRunning)
	}
}

func TestProbeMissingFile(t *testing.T) {
	t.Parallel()
	_, held, err := Probe(filepath.Join(t.TempDir(), "loop.lock"))
	if err != nil || held {
		t.Errorf("held = %v, err = %v", held, err)
	}
}

func TestProbeFreeLock(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "loop.lock")
	l, err := Acquire(p, "milestone M-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if _, held, err := Probe(p); err != nil || held {
		t.Errorf("held = %v, err = %v", held, err)
	}
	again, err := Acquire(p, "milestone M-2")
	if err != nil {
		t.Fatalf("Probe left the lock held: %v", err)
	}
	_ = again.Release()
}

func TestProbeHeld(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "loop.lock")
	l, err := Acquire(p, "milestone M-3")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()
	h, held, err := Probe(p)
	if err != nil {
		t.Fatal(err)
	}
	if !held {
		t.Skip("locking is a no-op on this platform")
	}
	if h.PID != os.Getpid() || h.Milestone != "M-3" || h.Started.IsZero() {
		t.Errorf("holder = %+v", h)
	}
}

func TestProbeUnparsableHolder(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "loop.lock")
	l, err := Acquire(p, "milestone M-3")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()
	if err := os.WriteFile(p, []byte("garbage\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h, held, err := Probe(p)
	if err != nil {
		t.Fatal(err)
	}
	if !held {
		t.Skip("locking is a no-op on this platform")
	}
	if h != (Holder{}) {
		t.Errorf("holder = %+v, want empty", h)
	}
}

func TestParseHolderBothForms(t *testing.T) {
	t.Parallel()
	const started = "2026-12-19T10:11:12Z"
	at, err := time.Parse(time.RFC3339, started)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, text string
		want       Holder
	}{
		{"default lock", "pid 7, milestone M-3, started " + started + "\n",
			Holder{PID: 7, Milestone: "M-3", Started: at}},
		{"shared lock", "pid 7, milestone M-3, started " + started + ", /work/proj\n",
			Holder{PID: 7, Milestone: "M-3", Started: at, Checkout: "/work/proj"}},
		{"separator in the directory", "pid 7, milestone M-3, started " + started + ", /work/a, b",
			Holder{PID: 7, Milestone: "M-3", Started: at, Checkout: "/work/a, b"}},
		{"one-off", "pid 7, task T-4, started " + started, Holder{}},
		{"shared one-off", "pid 7, task T-4, started " + started + ", /work/proj", Holder{Checkout: "/work/proj"}},
		{"unknown owner", "pid 7, other, started " + started + ", /work/proj", Holder{}},
		{"bad pid", "pid x, milestone M-3, started " + started + ", /work/proj", Holder{}},
		{"bad time", "pid 7, milestone M-3, started now", Holder{}},
		{"too short", "pid 7, milestone M-3", Holder{}},
		{"empty", "", Holder{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := parseHolder(tc.text); got != tc.want {
				t.Errorf("parseHolder(%q) = %+v, want %+v", tc.text, got, tc.want)
			}
		})
	}
}

func TestAcquireErrorNamesCheckout(t *testing.T) {
	t.Parallel()
	if runtimeNoLock() {
		t.Skip("locking is a no-op on this platform")
	}
	p := filepath.Join(t.TempDir(), "ralph.db.loop.lock")
	checkout := filepath.Join(t.TempDir(), "clone")
	l, err := Acquire(p, "milestone M-3", InCheckout(checkout))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()

	_, err = Acquire(p, "second")
	if !errors.Is(err, ErrLoopRunning) || !strings.Contains(err.Error(), checkout) {
		t.Errorf("Acquire = %v, want ErrLoopRunning naming %s", err, checkout)
	}
	h, held, err := Probe(p)
	if err != nil || !held || h.Checkout != checkout || h.Milestone != "M-3" {
		t.Errorf("Probe = %+v, %v, %v", h, held, err)
	}
	err = NewGuard(p)(context.Background(), "delete", "task T-9", []int64{3})
	if !errors.Is(err, ErrLoopRunning) || !strings.Contains(err.Error(), "in "+checkout+" is working on M-3") {
		t.Errorf("guard = %v, want ErrLoopRunning naming %s", err, checkout)
	}
}
