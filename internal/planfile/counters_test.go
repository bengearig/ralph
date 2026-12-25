package planfile

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func counterFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, countersDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadCounters(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if got, err := ReadCounters(dir); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("without a directory: %v, %v", got, err)
	}
	counterFile(t, dir, "abc", "1\n")
	counterFile(t, dir, "crlf", "12\r\n")
	counterFile(t, dir, "100", "  7 ")
	counterFile(t, dir, ".tmp-1", "junk")
	if err := os.Mkdir(filepath.Join(dir, countersDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ReadCounters(dir)
	if want := map[string]int64{"abc": 1, "crlf": 12, "100": 7}; err != nil || !maps.Equal(got, want) {
		t.Errorf("counters = %v, %v, want %v", got, err, want)
	}
}

func TestReadCountersRefuses(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{
		"empty":    "",
		"zero":     "0\n",
		"negative": "-1\n",
		"signed":   "+1\n",
		"text":     "three\n",
		"two":      "1\n2\n",
		"huge":     "99999999999999999999\n",
		"conflict": "<<<<<<< HEAD\n3\n=======\n4\n>>>>>>> theirs\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			counterFile(t, dir, "abc", content)
			_, err := ReadCounters(dir)
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "counters/abc") ||
				!strings.Contains(err.Error(), "keep the larger number") {
				t.Errorf("err = %v", err)
			}
		})
	}
	t.Run("file name", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		counterFile(t, dir, "a b", "1\n")
		if _, err := ReadCounters(dir); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "counters/a b") {
			t.Errorf("err = %v", err)
		}
	})
}

func TestWriteCounter(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, n := range []int64{1, 41} {
		if err := WriteCounter(dir, "abc", n); err != nil {
			t.Fatal(err)
		}
		if got, err := ReadCounters(dir); err != nil || got["abc"] != n {
			t.Errorf("counters = %v, %v, want %d", got, err, n)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, countersDir, "abc"))
	if err != nil || string(data) != "41\n" {
		t.Errorf("file = %q, %v", data, err)
	}
	for _, tc := range []struct {
		store string
		n     int64
	}{{"abc", 0}, {"../abc", 1}, {"", 1}} {
		if err := WriteCounter(dir, tc.store, tc.n); !errors.Is(err, ErrInvalid) {
			t.Errorf("WriteCounter(%q, %d) = %v", tc.store, tc.n, err)
		}
	}
}

func TestWriteDirLeavesCounters(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := WriteCounter(dir, "abc", 3); err != nil {
		t.Fatal(err)
	}
	ch, err := WriteDir(dir, nil)
	if err != nil || len(ch.Removed) != 0 {
		t.Fatalf("changes = %+v, %v", ch, err)
	}
	if got, err := ReadCounters(dir); err != nil || got["abc"] != 3 {
		t.Errorf("counters = %v, %v", got, err)
	}
}
