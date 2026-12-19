package looplock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGuard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("no lock file", func(t *testing.T) {
		t.Parallel()
		guard := NewGuard(filepath.Join(t.TempDir(), "loop.lock"))
		if err := guard(ctx, "delete", "task T-1", []int64{3}); err != nil {
			t.Errorf("err = %v, want nil", err)
		}
	})

	t.Run("known holder", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(t.TempDir(), "loop.lock")
		l, err := Acquire(p, "milestone M-3")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Release() }()
		if runtimeNoLock() {
			t.Skip("locking is a no-op on this platform")
		}
		guard := NewGuard(p)
		err = guard(ctx, "delete", "task T-9", []int64{3})
		if !errors.Is(err, ErrLoopRunning) {
			t.Fatalf("err = %v, want ErrLoopRunning", err)
		}
		for _, want := range []string{"delete", "task T-9", fmt.Sprintf("pid %d", os.Getpid()), "M-3"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("err = %q, want it to contain %q", err, want)
			}
		}
		if err := guard(ctx, "delete", "task T-9", []int64{4}); err != nil {
			t.Errorf("other milestone: err = %v, want nil", err)
		}
		if err := guard(ctx, "archive", "initiative I-1", nil); err != nil {
			t.Errorf("no milestones: err = %v, want nil", err)
		}
	})

	t.Run("unparsable holder", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(t.TempDir(), "loop.lock")
		l, err := Acquire(p, "milestone M-3")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Release() }()
		if runtimeNoLock() {
			t.Skip("locking is a no-op on this platform")
		}
		if err := os.WriteFile(p, []byte("garbage\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		guard := NewGuard(p)
		for _, ids := range [][]int64{{4}, nil} {
			err := guard(ctx, "archive", "initiative I-1", ids)
			if !errors.Is(err, ErrLoopRunning) || !strings.Contains(err.Error(), "holder unknown") {
				t.Errorf("ids %v: err = %v, want ErrLoopRunning with holder unknown", ids, err)
			}
		}
	})
}
