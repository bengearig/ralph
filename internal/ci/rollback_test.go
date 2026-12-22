package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func afterCutover(t *testing.T) *cutoverFixture {
	t.Helper()
	f := newCutoverFixture(t, fixtureOptions{runs: true, emptyConfig: true})
	store := filepath.Join(f.repo, ".ralph")
	poc := filepath.Join(f.repo, ".ralph-poc")
	if err := os.MkdirAll(poc, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ralph.db", "runs"} {
		if err := os.Rename(filepath.Join(store, name), filepath.Join(poc, name)); err != nil {
			t.Fatal(err)
		}
	}
	res := f.run(t, f.repo, newBinary(t), "--project-dir", f.repo, "init")
	if res.code != 0 {
		t.Fatalf("init: exit %d\n%s%s", res.code, res.stdout, res.stderr)
	}
	return f
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestRollbackScript(t *testing.T) {
	t.Parallel()
	skipCutoverTest(t)
	script := scriptPath(t, "rollback-cutover.sh")

	t.Run("rolls back", func(t *testing.T) {
		t.Parallel()
		original := newCutoverFixture(t, fixtureOptions{runs: true, emptyConfig: true})
		wantStore := digest(t, filepath.Join(original.repo, ".ralph"))

		f := afterCutover(t)
		// The first command to open the store writes the checkout's record.
		if res := f.run(t, f.repo, newBinary(t), "--project-dir", f.repo, "status"); res.code != 0 {
			t.Fatalf("status: exit %d\n%s%s", res.code, res.stdout, res.stderr)
		}
		newDB, err := os.ReadFile(filepath.Join(f.repo, ".ralph", "ralph.db"))
		if err != nil {
			t.Fatal(err)
		}

		res := f.runScript(t, script, "--repo", f.repo)
		if res.code != 0 {
			t.Fatalf("exit %d\n%s%s", res.code, res.stdout, res.stderr)
		}
		if !strings.Contains(res.stdout, "next: git revert the cutover commits") {
			t.Errorf("no next line in output:\n%s", res.stdout)
		}
		if got := digest(t, filepath.Join(f.repo, ".ralph")); got != wantStore {
			t.Errorf(".ralph differs from the original:\n%s\nwant:\n%s", got, wantStore)
		}
		if _, err := os.Stat(filepath.Join(f.repo, ".ralph-poc")); !os.IsNotExist(err) {
			t.Errorf(".ralph-poc still exists: %v", err)
		}
		stamps := listDir(t, filepath.Join(f.repo, ".ralph-rolled-back"))
		if len(stamps) != 1 {
			t.Fatalf("rolled-back directories = %v, want one", stamps)
		}
		kept, err := os.ReadFile(filepath.Join(f.repo, ".ralph-rolled-back", stamps[0], "ralph.db"))
		if err != nil {
			t.Fatal(err)
		}
		if string(kept) != string(newDB) {
			t.Error("the new store's database was not kept intact")
		}
		if _, err := os.Stat(filepath.Join(f.repo, ".ralph-rolled-back", stamps[0], "ralph.db.store_id")); err != nil {
			t.Errorf("the new store's record was not kept: %v", err)
		}
		if status := f.git(t, "status", "--porcelain"); status != "" {
			t.Errorf("git status not empty:\n%s", status)
		}
	})

	t.Run("second run refuses", func(t *testing.T) {
		t.Parallel()
		f := afterCutover(t)
		if res := f.runScript(t, script, "--repo", f.repo); res.code != 0 {
			t.Fatalf("first run: exit %d\n%s%s", res.code, res.stdout, res.stderr)
		}
		before := digest(t, f.repo)
		res := f.runScript(t, script, "--repo", f.repo)
		if res.code != 1 || !strings.HasPrefix(res.stderr, "rollback: ") {
			t.Errorf("exit %d, stderr %q; want exit 1 and a rollback: message", res.code, res.stderr)
		}
		if after := digest(t, f.repo); after != before {
			t.Errorf("second run changed the repository")
		}
	})

	refusals := []struct {
		name  string
		setup func(t *testing.T, f *cutoverFixture)
	}{
		{"no poc database", func(t *testing.T, f *cutoverFixture) {
			if err := os.Remove(filepath.Join(f.repo, ".ralph-poc", "ralph.db")); err != nil {
				t.Fatal(err)
			}
		}},
		{"loop lock", func(t *testing.T, f *cutoverFixture) {
			if err := os.WriteFile(filepath.Join(f.repo, ".ralph", "loop.lock"), []byte("pid 4242\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"name collision", func(t *testing.T, f *cutoverFixture) {
			if err := os.WriteFile(filepath.Join(f.repo, ".ralph-poc", "extra.txt"), []byte("poc\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.repo, ".ralph", "extra.txt"), []byte("new\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range refusals {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			t.Parallel()
			f := afterCutover(t)
			tc.setup(t, f)
			before := digest(t, f.repo)
			res := f.runScript(t, script, "--repo", f.repo)
			if res.code != 1 || !strings.HasPrefix(res.stderr, "rollback: ") {
				t.Errorf("exit %d, stderr %q; want exit 1 and a rollback: message", res.code, res.stderr)
			}
			if after := digest(t, f.repo); after != before {
				t.Errorf("a refused run changed the repository")
			}
		})
	}

	t.Run("loop lock content is printed", func(t *testing.T) {
		t.Parallel()
		f := afterCutover(t)
		if err := os.WriteFile(filepath.Join(f.repo, ".ralph", "loop.lock"), []byte("pid 4242\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		res := f.runScript(t, script, "--repo", f.repo)
		if !strings.Contains(res.stderr, "pid 4242") {
			t.Errorf("stderr does not show the lock content: %q", res.stderr)
		}
	})

	t.Run("dry run", func(t *testing.T) {
		t.Parallel()
		f := afterCutover(t)
		before := digest(t, f.repo)
		res := f.runScript(t, script, "--repo", f.repo, "--dry-run")
		if res.code != 0 {
			t.Fatalf("exit %d\n%s%s", res.code, res.stdout, res.stderr)
		}
		if after := digest(t, f.repo); after != before {
			t.Error("dry run changed the repository")
		}
		if !strings.Contains(res.stdout, "==> would move") {
			t.Errorf("no planned moves in output:\n%s", res.stdout)
		}
	})

	t.Run("help", func(t *testing.T) {
		t.Parallel()
		f := newCutoverFixture(t, fixtureOptions{})
		res := f.runScript(t, script, "--help")
		if res.code != 0 || !strings.Contains(res.stdout, "Usage:") {
			t.Errorf("exit %d, stdout %q", res.code, res.stdout)
		}
	})

	t.Run("unknown option", func(t *testing.T) {
		t.Parallel()
		f := newCutoverFixture(t, fixtureOptions{})
		res := f.runScript(t, script, "--bogus")
		if res.code != 2 {
			t.Errorf("exit %d, want 2; stderr %q", res.code, res.stderr)
		}
	})

	t.Run("syntax", func(t *testing.T) {
		t.Parallel()
		if out, err := exec.CommandContext(t.Context(), "sh", "-n", script).CombinedOutput(); err != nil {
			t.Fatalf("sh -n: %v\n%s", err, out)
		}
	})

	t.Run("shellcheck", func(t *testing.T) {
		t.Parallel()
		path, err := exec.LookPath("shellcheck")
		if err != nil {
			t.Skip("shellcheck not found")
		}
		if out, err := exec.CommandContext(t.Context(), path, script).CombinedOutput(); err != nil {
			t.Fatalf("shellcheck: %v\n%s", err, out)
		}
	})
}
