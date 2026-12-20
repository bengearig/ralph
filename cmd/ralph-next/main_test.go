package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/bengearig/ralph/internal/errs"
)

func TestExitCode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		err       error
		code      int
		wantPrint bool
	}{
		{"nil", nil, 0, false},
		{"interrupted", errs.ErrInterrupted, 130, false},
		{"not implemented", errs.ErrNotImplemented, 2, true},
		{"needs human", errs.ErrNeedsHuman, 3, true},
		{"wrapped needs human", fmt.Errorf("task: %w", errs.ErrNeedsHuman), 3, true},
		{"plain", errors.New("boom"), 1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			code, print := exitCode(tt.err)
			if code != tt.code || print != tt.wantPrint {
				t.Errorf("exitCode(%v) = (%d, %v), want (%d, %v)", tt.err, code, print, tt.code, tt.wantPrint)
			}
		})
	}
}

func TestIsTerminalFile(t *testing.T) {
	t.Parallel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	regular, err := os.Create(filepath.Join(t.TempDir(), "f"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = regular.Close() })
	for name, f := range map[string]*os.File{"pipe read": r, "pipe write": w, "regular file": regular} {
		if isTerminalFile(f) {
			t.Errorf("%s reported as a terminal", name)
		}
	}
}

func TestStdoutSizeNotATerminal(t *testing.T) {
	t.Parallel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	if width, height, ok := fileSize(w); ok || width != 0 || height != 0 {
		t.Errorf("fileSize(pipe) = %d, %d, %v; want 0, 0, false", width, height, ok)
	}
}
