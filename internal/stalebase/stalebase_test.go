package stalebase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/errs"
	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/gittest"
)

// TestMain gives every test one throwaway HOME and git identity, so tests need
// no per-test environment and can run in parallel.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "ralph-stalebase-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	env := map[string]string{
		"HOME":                home,
		"XDG_CONFIG_HOME":     home,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME":     "Ralph Test",
		"GIT_COMMITTER_NAME":  "Ralph Test",
		"GIT_AUTHOR_EMAIL":    "ralph@example.com",
		"GIT_COMMITTER_EMAIL": "ralph@example.com",
		"GIT_AUTHOR_DATE":     "2026-01-02T03:04:05Z",
		"GIT_COMMITTER_DATE":  "2026-01-02T03:04:05Z",
	}
	for k, v := range env {
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintln(os.Stderr, err)
			_ = os.RemoveAll(home)
			os.Exit(1)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

func gitCmd(t testing.TB, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitFile(t testing.TB, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", name)
	gitCmd(t, dir, "commit", "--quiet", "-m", "add "+name)
}

// env is a work tree on main with a bare origin that has main pushed.
type env struct {
	repo git.Repo
	bare string
}

// workTree is main with the base commit, before any remote exists.
var workTree = gittest.NewTemplate(func(t testing.TB, dir string) {
	gitCmd(t, dir, "init", "--quiet", "--initial-branch=main")
	commitFile(t, dir, "base.txt")
})

func newEnv(t *testing.T) env {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir, bare := workTree.Restore(t), t.TempDir()
	gitCmd(t, bare, "init", "--quiet", "--bare", "--initial-branch=main")
	gitCmd(t, dir, "push", "--quiet", bare, "main")
	gitCmd(t, dir, "remote", "add", "origin", bare)
	gitCmd(t, dir, "fetch", "--quiet", "origin")
	return env{repo: git.Repo{Dir: dir}, bare: bare}
}

func (e env) dir() string { return e.repo.Dir }

// advance adds n commits to main on the bare remote.
func (e env) advance(t *testing.T, n int) {
	t.Helper()
	clone := t.TempDir()
	gitCmd(t, clone, "clone", "--quiet", e.bare, ".")
	for i := 0; i < n; i++ {
		commitFile(t, clone, fmt.Sprintf("remote-%d.txt", i))
	}
	gitCmd(t, clone, "push", "--quiet", "origin", "main")
}

func (e env) in(mode string) Input {
	return Input{Repo: e.repo, Remote: "origin", Branch: "main", Mode: mode}
}

func TestEnsureCurrentAndAhead(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	res, err := Ensure(context.Background(), e.in(config.StaleBaseRefuse), Options{})
	if err != nil || res.Skipped || res.Synced || len(res.Warnings) != 0 || len(res.Notices) != 0 || res.Status.State != git.BaseCurrent {
		t.Fatalf("current: %+v, %v", res, err)
	}
	commitFile(t, e.dir(), "ahead.txt")
	res, err = Ensure(context.Background(), e.in(config.StaleBaseRefuse), Options{})
	if err != nil || len(res.Warnings) != 0 || len(res.Notices) != 0 || res.Status.State != git.BaseAhead {
		t.Fatalf("ahead: %+v, %v", res, err)
	}
}

func TestEnsureMissingLocalBase(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	gitCmd(t, e.dir(), "switch", "--quiet", "-c", "work")
	gitCmd(t, e.dir(), "branch", "-D", "main")
	res, err := Ensure(context.Background(), e.in(config.StaleBaseRefuse), Options{})
	if err != nil || len(res.Warnings) != 0 || len(res.Notices) != 0 || res.Status != (git.BaseStatus{}) {
		t.Fatalf("%+v, %v", res, err)
	}
}

func TestEnsureBehindRefuses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.advance(t, 2)
	before := gitCmd(t, e.dir(), "rev-parse", "main")
	res, err := Ensure(context.Background(), e.in(config.StaleBaseRefuse), Options{})
	if !errors.Is(err, errs.ErrNeedsHuman) {
		t.Fatalf("err = %v, want ErrNeedsHuman", err)
	}
	for _, want := range []string{"2 commit(s) behind", " sync", "git.stale_base"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err %q lacks %q", err, want)
		}
	}
	if res.Status.State != git.BaseBehind {
		t.Errorf("status = %+v", res.Status)
	}
	if got := gitCmd(t, e.dir(), "rev-parse", "main"); got != before {
		t.Errorf("main moved to %s", got)
	}
}

func TestEnsureBehindSyncs(t *testing.T) {
	t.Parallel()
	for _, checkedOut := range []bool{true, false} {
		e := newEnv(t)
		if !checkedOut {
			gitCmd(t, e.dir(), "switch", "--quiet", "-c", "work")
		}
		e.advance(t, 2)
		res, err := Ensure(context.Background(), e.in(config.StaleBaseSync), Options{})
		if err != nil {
			t.Fatalf("checked out %v: %v", checkedOut, err)
		}
		if !res.Synced || len(res.Notices) != 1 || res.Notices[0] != "fast-forwarded main to origin/main (2 commit(s))" {
			t.Fatalf("checked out %v: result = %+v", checkedOut, res)
		}
		if got, want := gitCmd(t, e.dir(), "rev-parse", "main"), gitCmd(t, e.bare, "rev-parse", "main"); got != want {
			t.Errorf("checked out %v: main = %s, want %s", checkedOut, got, want)
		}
	}
}

func TestEnsureSyncDirtyRefuses(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.advance(t, 1)
	if err := os.WriteFile(filepath.Join(e.dir(), "base.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := gitCmd(t, e.dir(), "rev-parse", "main")
	_, err := Ensure(context.Background(), e.in(config.StaleBaseSync), Options{})
	if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "could not fast-forward main") {
		t.Fatalf("err = %v", err)
	}
	if got := gitCmd(t, e.dir(), "rev-parse", "main"); got != before {
		t.Errorf("main moved to %s", got)
	}
}

func TestEnsureDivergedRefusesInBothModes(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{config.StaleBaseRefuse, config.StaleBaseSync} {
		e := newEnv(t)
		e.advance(t, 2)
		commitFile(t, e.dir(), "local.txt")
		before := gitCmd(t, e.dir(), "rev-parse", "main")
		_, err := Ensure(context.Background(), e.in(mode), Options{})
		if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), "have diverged (1 ahead, 2 behind)") {
			t.Fatalf("%s: err = %v", mode, err)
		}
		if got := gitCmd(t, e.dir(), "rev-parse", "main"); got != before {
			t.Errorf("%s: main moved to %s", mode, got)
		}
	}
}

func TestEnsureFetchFailures(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	gitCmd(t, e.dir(), "remote", "add", "gone", filepath.Join(t.TempDir(), "missing"))
	tests := []struct {
		name           string
		remote, branch string
		want           string
	}{
		{"unknown remote", "nowhere", "main", "could not fetch nowhere/main"},
		{"unreachable path", "gone", "main", "could not fetch gone/main"},
		{"missing branch", "origin", "absent", "could not fetch origin/absent"},
	}
	for _, tt := range tests {
		in := e.in(config.StaleBaseRefuse)
		in.Remote, in.Branch = tt.remote, tt.branch
		_, err := Ensure(context.Background(), in, Options{})
		if !errors.Is(err, errs.ErrNeedsHuman) || !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "--force") {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
}

func TestEnsureForceSkipsFetch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	gitCmd(t, e.dir(), "update-ref", "-d", "refs/remotes/origin/main")
	in := e.in(config.StaleBaseRefuse)
	in.Remote = "nowhere"
	res, err := Ensure(context.Background(), in, Options{Force: true})
	if err != nil || !res.Skipped {
		t.Fatalf("%+v, %v", res, err)
	}
	if out := gitCmd(t, e.dir(), "for-each-ref", "refs/remotes"); out != "" {
		t.Errorf("remote-tracking refs created: %s", out)
	}
}

func TestEnsureDryRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, mode := range []string{config.StaleBaseRefuse, config.StaleBaseSync} {
		e := newEnv(t)
		e.advance(t, 2)
		localBefore := gitCmd(t, e.dir(), "rev-parse", "main")

		res, err := Ensure(ctx, e.in(mode), Options{DryRun: true})
		if err != nil || res.Synced || len(res.Warnings) != 1 {
			t.Fatalf("%s behind: %+v, %v", mode, res, err)
		}
		if mode == config.StaleBaseSync {
			if res.Warnings[0] != "would fast-forward main to origin/main (2 commit(s))" {
				t.Errorf("warning = %q", res.Warnings[0])
			}
		} else if !strings.HasPrefix(res.Warnings[0], "would refuse: local main is 2 commit(s) behind origin/main") {
			t.Errorf("warning = %q", res.Warnings[0])
		}
		if got := gitCmd(t, e.dir(), "rev-parse", "main"); got != localBefore {
			t.Errorf("%s: main moved", mode)
		}

		in := e.in(mode)
		in.Remote = "nowhere"
		res, err = Ensure(ctx, in, Options{DryRun: true})
		if err != nil || len(res.Warnings) != 1 || !strings.HasPrefix(res.Warnings[0], "would refuse: could not fetch nowhere/main") {
			t.Fatalf("%s fetch failure: %+v, %v", mode, res, err)
		}
	}
}

func TestEnsureValidatesInput(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	good := e.in(config.StaleBaseRefuse)
	tests := []struct {
		name   string
		mutate func(*Input)
	}{
		{"unknown mode", func(in *Input) { in.Mode = "merge" }},
		{"blank mode", func(in *Input) { in.Mode = "" }},
		{"blank remote", func(in *Input) { in.Remote = " " }},
		{"blank branch", func(in *Input) { in.Branch = "" }},
	}
	for _, tt := range tests {
		in := good
		tt.mutate(&in)
		if _, err := Ensure(context.Background(), in, Options{}); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", tt.name, err)
		}
	}
}
