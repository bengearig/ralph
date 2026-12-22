package storecheck

import (
	"errors"
	"os"
	"testing"

	"github.com/bengearig/ralph/internal/names"
)

func record(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestVerifyWritesFirstTime(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := Verify(dir, "db", "abc"); err != nil {
		t.Fatal(err)
	}
	if got := record(t, dir); got != "abc\n" {
		t.Errorf("record = %q", got)
	}
}

func TestVerifySameIDPasses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for range 2 {
		if err := Verify(dir, "db", "abc"); err != nil {
			t.Fatal(err)
		}
	}
	if got := record(t, dir); got != "abc\n" {
		t.Errorf("record = %q", got)
	}
}

func TestVerifyDifferentIDFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := Record(dir, "abc"); err != nil {
		t.Fatal(err)
	}
	err := Verify(dir, "/shared/ralph.db", "xyz")
	want := "this checkout last used store abc, but /shared/ralph.db holds store xyz; " +
		"if the change is intended, delete " + Path(dir) + " and run the command again"
	if !errors.Is(err, ErrStoreChanged) || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
	if got := record(t, dir); got != "abc\n" {
		t.Errorf("record = %q, want it kept", got)
	}
}

func TestVerifyEmptyFileRewritten(t *testing.T) {
	t.Parallel()
	for _, body := range []string{"", " \n"} {
		dir := t.TempDir()
		if err := os.WriteFile(Path(dir), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Verify(dir, "db", "abc"); err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		if got := record(t, dir); got != "abc\n" {
			t.Errorf("%q: record = %q", body, got)
		}
	}
}

func TestRecordReplaces(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, id := range []string{"abc", "xyz"} {
		if err := Record(dir, id); err != nil {
			t.Fatal(err)
		}
		if got := record(t, dir); got != id+"\n" {
			t.Errorf("record = %q, want %q", got, id)
		}
	}
}

func TestVerifyWriteIsAtomic(t *testing.T) {
	t.Parallel()
	only := func(dir string) {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != names.StoreIDFile {
			t.Errorf("directory holds %v, want only the record", entries)
		}
	}

	dir := t.TempDir()
	if err := Verify(dir, "db", "abc"); err != nil {
		t.Fatal(err)
	}
	only(dir)
	if err := Record(dir, "xyz"); err != nil {
		t.Fatal(err)
	}
	only(dir)

	// A directory in the record's place is unreadable and cannot be replaced.
	blocked := t.TempDir()
	if err := os.Mkdir(Path(blocked), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Verify(blocked, "db", "abc"); err == nil {
		t.Error("Verify succeeded without writing the record")
	}
	only(blocked)
}
