package looplock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

func TestPath(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if got, want := Path(dir), filepath.Join(dir, names.ProjectDir, "loop.lock"); got != want {
		t.Errorf("Path = %q, want %q", got, want)
	}
}
