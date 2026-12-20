package version

import "testing"

func TestGetDefaults(t *testing.T) {
	t.Parallel()

	if got := Get().Version; got != "dev" {
		t.Fatalf("Version = %q, want %q", got, "dev")
	}
}

func TestGetKeepsStampedCommit(t *testing.T) { // allow-serial: changes the package-level Commit
	old := Commit
	t.Cleanup(func() { Commit = old })
	Commit = "abc123"

	got := Get()
	if got.Commit != "abc123" {
		t.Fatalf("Commit = %q, want %q", got.Commit, "abc123")
	}
	if got.Dirty {
		t.Fatal("Dirty = true, want false")
	}
}
