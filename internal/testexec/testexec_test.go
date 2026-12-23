package testexec

import (
	"errors"
	"io/fs"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteFileCanBeExecutedAtOnce(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	path := filepath.Join(t.TempDir(), "script")
	if err := WriteFile(path, []byte("#!/bin/sh\necho ran\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), path).CombinedOutput()
	if err != nil || string(out) != "ran\n" {
		t.Errorf("output = %q, err = %v", out, err)
	}
}

func TestWriteFileReportsErrors(t *testing.T) {
	t.Parallel()
	err := WriteFile(filepath.Join(t.TempDir(), "missing", "script"), nil, 0o755)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want fs.ErrNotExist", err)
	}
}
