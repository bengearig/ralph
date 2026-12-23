package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/testexec"
)

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCutoverScript(t *testing.T) {
	t.Parallel()
	skipCutoverTest(t)
	script := scriptPath(t, "cutover.sh")

	t.Run("success", func(t *testing.T) {
		t.Parallel()
		f := newCutoverFixture(t, fixtureOptions{runs: true, emptyConfig: true})
		bin := newBinary(t)
		original := readFile(t, filepath.Join(f.repo, ".ralph", "ralph.db"))
		wantRuns := digest(t, filepath.Join(f.repo, ".ralph", "runs"))

		res := f.runScript(t, script, "--repo", f.repo, "--new", bin)
		if res.code != 0 {
			t.Fatalf("exit %d\n%s%s", res.code, res.stdout, res.stderr)
		}
		if got := readFile(t, filepath.Join(f.repo, ".ralph-poc", "ralph.db")); string(got) != string(original) {
			t.Error(".ralph-poc/ralph.db differs from the original")
		}
		if got := digest(t, filepath.Join(f.repo, ".ralph-poc", "runs")); got != wantRuns {
			t.Errorf("runs moved wrongly:\n%s\nwant:\n%s", got, wantRuns)
		}
		if _, err := os.Stat(filepath.Join(f.repo, ".ralph", "runs")); !os.IsNotExist(err) {
			t.Errorf(".ralph/runs still exists: %v", err)
		}
		if _, err := os.Stat(filepath.Join(f.repo, ".ralph", "ralph.db")); err != nil {
			t.Errorf("no new database: %v", err)
		}
		list := f.run(t, f.repo, bin, "--project-dir", f.repo, "task", "list", "--json")
		if list.code != 0 || !strings.Contains(list.stdout, "T-1") {
			t.Errorf("task list: exit %d, stdout %q, stderr %q", list.code, list.stdout, list.stderr)
		}
		verify := f.run(t, f.repo, bin, "--project-dir", f.repo, "migrate", "verify", "--from", filepath.Join(f.repo, ".ralph-poc", "ralph.db"))
		if verify.code != 0 {
			t.Errorf("migrate verify: exit %d\n%s%s", verify.code, verify.stdout, verify.stderr)
		}
		if status := f.git(t, "status", "--porcelain"); status != "" {
			t.Errorf("git status not empty:\n%s", status)
		}
		if !strings.Contains(res.stdout, "next: run \"ralph index --rebuild\"") {
			t.Errorf("no next line in output:\n%s", res.stdout)
		}
	})

	t.Run("migration failure rolls back", func(t *testing.T) {
		t.Parallel()
		f := newCutoverFixture(t, fixtureOptions{runs: true, emptyConfig: true, version12: true})
		before := digest(t, f.repo)

		res := f.runScript(t, script, "--repo", f.repo, "--new", newBinary(t))
		if res.code != 1 {
			t.Fatalf("exit %d, want 1\n%s%s", res.code, res.stdout, res.stderr)
		}
		if !strings.Contains(res.stdout+res.stderr, "the rollback succeeded") {
			t.Errorf("output does not say the rollback succeeded:\n%s%s", res.stdout, res.stderr)
		}
		if _, err := os.Stat(filepath.Join(f.repo, ".ralph-poc")); !os.IsNotExist(err) {
			t.Errorf(".ralph-poc still exists: %v", err)
		}
		// The rolled-back store is kept aside, so compare everything else.
		if err := os.RemoveAll(filepath.Join(f.repo, ".ralph-rolled-back")); err != nil {
			t.Fatal(err)
		}
		if after := digest(t, f.repo); after != before {
			t.Errorf("repository differs after the rollback:\n%s\nwant:\n%s", after, before)
		}
	})

	refusals := []struct {
		name  string
		setup func(t *testing.T, f *cutoverFixture) (newBin string)
	}{
		{"dirty working tree", func(t *testing.T, f *cutoverFixture) string {
			if err := os.WriteFile(filepath.Join(f.repo, "CLAUDE.md"), []byte("changed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return newBinary(t)
		}},
		{"existing poc directory", func(t *testing.T, f *cutoverFixture) string {
			if err := os.MkdirAll(filepath.Join(f.repo, ".ralph-poc"), 0o755); err != nil {
				t.Fatal(err)
			}
			return newBinary(t)
		}},
		{"loop lock", func(t *testing.T, f *cutoverFixture) string {
			if err := os.WriteFile(filepath.Join(f.repo, ".ralph", "loop.lock"), []byte("pid 4242, milestone M-1, started now\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return newBinary(t)
		}},
		{"missing database", func(t *testing.T, f *cutoverFixture) string {
			if err := os.Remove(filepath.Join(f.repo, ".ralph", "ralph.db")); err != nil {
				t.Fatal(err)
			}
			return newBinary(t)
		}},
		{"not the new binary", func(t *testing.T, f *cutoverFixture) string {
			path := filepath.Join(t.TempDir(), "old-ralph")
			if err := testexec.WriteFile(path, []byte("#!/bin/sh\necho \"unknown command\" >&2\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			return path
		}},
		{"invalid config", func(t *testing.T, f *cutoverFixture) string {
			if err := os.WriteFile(filepath.Join(f.repo, ".ralph", "config.yaml"), []byte("key: [unclosed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			f.git(t, "commit", "--quiet", "--all", "--message", "break the config")
			return newBinary(t)
		}},
	}
	for _, tc := range refusals {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			t.Parallel()
			f := newCutoverFixture(t, fixtureOptions{runs: true, emptyConfig: true})
			bin := tc.setup(t, f)
			before := digest(t, f.repo)
			res := f.runScript(t, script, "--repo", f.repo, "--new", bin)
			if res.code != 1 || !strings.HasPrefix(res.stderr, "cutover: ") && !strings.Contains(res.stderr, "\ncutover: ") {
				t.Errorf("exit %d, stderr %q; want exit 1 and a cutover: message", res.code, res.stderr)
			}
			if after := digest(t, f.repo); after != before {
				t.Error("a refused run changed the repository")
			}
		})
	}

	t.Run("loop lock content is printed", func(t *testing.T) {
		t.Parallel()
		f := newCutoverFixture(t, fixtureOptions{emptyConfig: true})
		if err := os.WriteFile(filepath.Join(f.repo, ".ralph", "loop.lock"), []byte("pid 4242, milestone M-1, started now\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		res := f.runScript(t, script, "--repo", f.repo, "--new", newBinary(t))
		if !strings.Contains(res.stderr, "pid 4242") {
			t.Errorf("stderr does not show the lock content: %q", res.stderr)
		}
	})

	t.Run("not the new binary is named", func(t *testing.T) {
		t.Parallel()
		f := newCutoverFixture(t, fixtureOptions{emptyConfig: true})
		path := filepath.Join(t.TempDir(), "old-ralph")
		if err := testexec.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		res := f.runScript(t, script, "--repo", f.repo, "--new", path)
		if !strings.Contains(res.stderr, "this is not the new binary") {
			t.Errorf("stderr = %q", res.stderr)
		}
	})

	t.Run("dry run", func(t *testing.T) {
		t.Parallel()
		f := newCutoverFixture(t, fixtureOptions{runs: true, emptyConfig: true})
		before := digest(t, f.repo)
		res := f.runScript(t, script, "--repo", f.repo, "--new", newBinary(t), "--dry-run")
		if res.code != 0 {
			t.Fatalf("exit %d\n%s%s", res.code, res.stdout, res.stderr)
		}
		if after := digest(t, f.repo); after != before {
			t.Error("dry run changed the repository")
		}
		for _, want := range []string{"==> would move", "migrate poc --from", "--dry-run"} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("output lacks %q:\n%s", want, res.stdout)
			}
		}
	})

	t.Run("rollback restores a success", func(t *testing.T) {
		t.Parallel()
		f := newCutoverFixture(t, fixtureOptions{runs: true, emptyConfig: true})
		wantStore := digest(t, filepath.Join(f.repo, ".ralph"))
		res := f.runScript(t, script, "--repo", f.repo, "--new", newBinary(t))
		if res.code != 0 {
			t.Fatalf("cutover: exit %d\n%s%s", res.code, res.stdout, res.stderr)
		}
		rb := f.runScript(t, scriptPath(t, "rollback-cutover.sh"), "--repo", f.repo)
		if rb.code != 0 {
			t.Fatalf("rollback: exit %d\n%s%s", rb.code, rb.stdout, rb.stderr)
		}
		if got := digest(t, filepath.Join(f.repo, ".ralph")); got != wantStore {
			t.Errorf(".ralph differs from the original:\n%s\nwant:\n%s", got, wantStore)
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

	t.Run("missing new", func(t *testing.T) {
		t.Parallel()
		f := newCutoverFixture(t, fixtureOptions{})
		res := f.runScript(t, script, "--repo", f.repo)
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
