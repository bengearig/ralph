package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

func git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func buildRepo(t testing.TB, dir string) {
	git(t, dir, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "empty"), 0o750); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "run.sh")
	git(t, dir, "commit", "--quiet", "-m", "built commit")
}

func TestTemplateRestoresFilesAndModes(t *testing.T) {
	t.Parallel()
	requireGit(t)
	dir := NewTemplate(buildRepo).Restore(t)
	for path, want := range map[string]os.FileMode{
		"run.sh": 0o755,
		"empty":  os.ModeDir | 0o750,
		".git":   os.ModeDir | 0o755,
	} {
		info, err := os.Stat(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != want {
			t.Errorf("%s mode = %v, want %v", path, info.Mode(), want)
		}
	}
}

func TestTemplateBuildsOnce(t *testing.T) {
	t.Parallel()
	requireGit(t)
	var builds atomic.Int32
	tpl := NewTemplate(func(t testing.TB, dir string) {
		builds.Add(1)
		buildRepo(t, dir)
	})
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() { tpl.Restore(t) })
	}
	wg.Wait()
	if got := builds.Load(); got != 1 {
		t.Errorf("builds = %d, want 1", got)
	}
}

func TestTemplateRestoreIsIsolated(t *testing.T) {
	t.Parallel()
	requireGit(t)
	tpl := NewTemplate(buildRepo)
	a, b := tpl.Restore(t), tpl.Restore(t)
	if err := os.WriteFile(filepath.Join(a, "only-a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b, "only-a.txt")); !os.IsNotExist(err) {
		t.Errorf("file written in one restore shows in another: %v", err)
	}
	if c := tpl.Restore(t); git(t, c, "status", "--porcelain") != "" {
		t.Error("a new restore is dirty")
	}
}

func TestTemplateKeepsGitUsable(t *testing.T) {
	t.Parallel()
	requireGit(t)
	dir := NewTemplate(buildRepo).Restore(t)
	if got := git(t, dir, "status", "--porcelain"); got != "" {
		t.Errorf("status = %q, want clean", got)
	}
	if got := git(t, dir, "log", "--format=%s"); got != "built commit" {
		t.Errorf("log = %q", got)
	}
}
