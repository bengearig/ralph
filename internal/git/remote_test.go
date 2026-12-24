package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/testexec"
)

// newRemote creates a bare repository and registers it as origin of r.
func newRemote(t *testing.T, r Repo) Repo {
	t.Helper()
	bare := Repo{Dir: t.TempDir()}
	mustRun(t, bare, "init", "--quiet", "--bare", "--initial-branch=main")
	mustRun(t, r, "remote", "add", "origin", bare.Dir)
	return bare
}

func TestPushNewBranchSetsUpstream(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRepo(t)
	bare := newRemote(t, r)
	if err := r.CreateBranch(ctx, "ralph/x", "main"); err != nil {
		t.Fatal(err)
	}
	addCommit(t, r, "x.txt")
	res, err := r.Push(ctx, "origin", "ralph/x")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Pushed || res.Remote != "origin" || res.Branch != "ralph/x" {
		t.Errorf("result = %+v", res)
	}
	if got, want := mustRun(t, bare, "rev-parse", "refs/heads/ralph/x"), mustRun(t, r, "rev-parse", "HEAD"); got != want {
		t.Errorf("remote tip = %s, want %s", got, want)
	}
	if got := mustRun(t, r, "config", "branch.ralph/x.remote"); got != "origin" {
		t.Errorf("branch remote = %q", got)
	}
	if got := mustRun(t, r, "config", "branch.ralph/x.merge"); got != "refs/heads/ralph/x" {
		t.Errorf("branch merge = %q", got)
	}
}

func TestPushAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRepo(t)
	bare := newRemote(t, r)
	if err := r.CreateBranch(ctx, "ralph/x", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Push(ctx, "origin", "ralph/x"); err != nil {
		t.Fatal(err)
	}
	res, err := r.Push(ctx, "origin", "ralph/x")
	if err != nil || res.Pushed {
		t.Fatalf("second push = %+v, %v; want Pushed false", res, err)
	}
	addCommit(t, r, "more.txt")
	res, err = r.Push(ctx, "origin", "ralph/x")
	if err != nil || !res.Pushed {
		t.Fatalf("push after commit = %+v, %v; want Pushed true", res, err)
	}
	if got, want := mustRun(t, bare, "rev-parse", "refs/heads/ralph/x"), mustRun(t, r, "rev-parse", "HEAD"); got != want {
		t.Errorf("remote tip = %s, want %s", got, want)
	}
}

func TestPushWhileAnotherBranchIsCheckedOut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRepo(t)
	bare := newRemote(t, r)
	if err := r.CreateBranch(ctx, "ralph/x", "main"); err != nil {
		t.Fatal(err)
	}
	addCommit(t, r, "x.txt")
	if err := r.Switch(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	res, err := r.Push(ctx, "origin", "ralph/x")
	if err != nil || !res.Pushed {
		t.Fatalf("push = %+v, %v", res, err)
	}
	if got, want := mustRun(t, bare, "rev-parse", "refs/heads/ralph/x"), mustRun(t, r, "rev-parse", "ralph/x"); got != want {
		t.Errorf("remote tip = %s, want %s", got, want)
	}
	if ok, _ := bare.RefExists(ctx, "refs/heads/main"); ok {
		t.Error("main should not have been pushed")
	}
}

func TestPushDivergedIsRejectedNotForced(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRepo(t)
	bare := newRemote(t, r)
	if err := r.CreateBranch(ctx, "ralph/x", "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Push(ctx, "origin", "ralph/x"); err != nil {
		t.Fatal(err)
	}
	other := Repo{Dir: t.TempDir()}
	mustRun(t, other, "clone", "--quiet", bare.Dir, other.Dir+"/w")
	clone := Repo{Dir: other.Dir + "/w"}
	mustRun(t, clone, "switch", "--quiet", "ralph/x")
	commitFile(t, clone, "remote.txt", "remote\n", "remote commit")
	mustRun(t, clone, "push", "--quiet", "origin", "HEAD:refs/heads/ralph/x")
	remoteTip := mustRun(t, bare, "rev-parse", "refs/heads/ralph/x")

	addCommit(t, r, "local.txt")
	res, err := r.Push(ctx, "origin", "ralph/x")
	var ge *Error
	if !errors.As(err, &ge) {
		t.Fatalf("err = %v, want *Error", err)
	}
	if res.Pushed {
		t.Error("Pushed should be false on failure")
	}
	if !strings.Contains(err.Error(), "rejected") {
		t.Errorf("error should carry git's rejection: %v", err)
	}
	if got := mustRun(t, bare, "rev-parse", "refs/heads/ralph/x"); got != remoteTip {
		t.Errorf("remote tip changed to %s from %s", got, remoteTip)
	}
}

func TestPushMissingRemote(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	_, err := r.Push(context.Background(), "nowhere", "main")
	var ge *Error
	if !errors.As(err, &ge) || !strings.Contains(err.Error(), "nowhere") {
		t.Fatalf("err = %v, want *Error mentioning the remote", err)
	}
}

func TestPushRejectsEmptyArguments(t *testing.T) {
	t.Parallel()
	// A directory that is not a repository would make any git run fail with *Error.
	r := Repo{Dir: t.TempDir()}
	for _, tc := range []struct{ remote, branch string }{{"", "main"}, {"origin", ""}} {
		_, err := r.Push(context.Background(), tc.remote, tc.branch)
		var ge *Error
		if err == nil || errors.As(err, &ge) {
			t.Errorf("Push(%q, %q) = %v, want a plain error", tc.remote, tc.branch, err)
		}
	}
}

// pushedRepo returns a repository with main pushed to a new origin.
func pushedRepo(t *testing.T) (Repo, Repo) {
	t.Helper()
	r := newRepo(t)
	bare := newRemote(t, r)
	mustRun(t, r, "push", "--quiet", "origin", "main")
	return r, bare
}

// advanceRemote adds n commits to branch on the bare remote through a scratch clone.
func advanceRemote(t *testing.T, bare Repo, branch string, n int) string {
	t.Helper()
	clone := Repo{Dir: t.TempDir()}
	mustRun(t, clone, "clone", "--quiet", bare.Dir, ".")
	if branch != "main" {
		if _, err := clone.run(context.Background(), "rev-parse", "--verify", "--quiet", "origin/"+branch); err == nil {
			mustRun(t, clone, "checkout", "--quiet", "-B", branch, "origin/"+branch)
		} else {
			mustRun(t, clone, "checkout", "--quiet", "-B", branch)
		}
	}
	var tip string
	for i := 0; i < n; i++ {
		tip = commitFile(t, clone, fmt.Sprintf("remote-%d.txt", i), filepath.Base(clone.Dir)+"\n", "remote commit")
	}
	mustRun(t, clone, "push", "--quiet", "origin", branch)
	return tip
}

func TestFetchBranchUpdatesOnlyRemoteTrackingRef(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, bare := pushedRepo(t)
	if _, err := r.run(ctx, "fetch", "--quiet", "origin"); err != nil {
		t.Fatal(err)
	}
	mustRun(t, r, "switch", "--quiet", "-c", "feature")
	commitFile(t, r, "f.txt", "f\n", "feature work")
	write(t, r.Dir, "README.md", "dirty\n")
	write(t, r.Dir, "untracked.txt", "u\n")
	mustRun(t, r, "add", "untracked.txt")
	mainBefore := mustRun(t, r, "rev-parse", "main")
	headBefore := mustRun(t, r, "rev-parse", "HEAD")
	statusBefore := mustRun(t, r, "status", "--porcelain")
	tip := advanceRemote(t, bare, "main", 2)
	if err := r.FetchBranch(ctx, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, r, "rev-parse", "refs/remotes/origin/main"); got != tip {
		t.Errorf("origin/main = %s, want %s", got, tip)
	}
	if got := mustRun(t, r, "rev-parse", "main"); got != mainBefore {
		t.Errorf("local main moved to %s", got)
	}
	if got := mustRun(t, r, "rev-parse", "HEAD"); got != headBefore {
		t.Errorf("HEAD moved to %s", got)
	}
	if got := mustRun(t, r, "symbolic-ref", "--short", "HEAD"); got != "feature" {
		t.Errorf("checked-out branch = %s", got)
	}
	if got := mustRun(t, r, "status", "--porcelain"); got != statusBefore {
		t.Errorf("status changed: %q, was %q", got, statusBefore)
	}
	if b, _ := os.ReadFile(filepath.Join(r.Dir, "README.md")); string(b) != "dirty\n" {
		t.Errorf("work tree file changed: %q", b)
	}
}

func TestFetchBranchLeavesOtherBranchesAndTags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, bare := pushedRepo(t)
	advanceRemote(t, bare, "other", 1)
	if err := r.FetchBranch(ctx, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	otherTip := advanceRemote(t, bare, "other", 1)
	mustRun(t, bare, "tag", "v1", "main")
	tip := advanceRemote(t, bare, "main", 1)
	if err := r.FetchBranch(ctx, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, r, "rev-parse", "refs/remotes/origin/main"); got != tip {
		t.Errorf("origin/main = %s, want %s", got, tip)
	}
	if ok, _ := r.RefExists(ctx, "refs/remotes/origin/other"); ok {
		t.Error("origin/other should not have been fetched")
	}
	if err := r.FetchBranch(ctx, "origin", "other"); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, r, "rev-parse", "refs/remotes/origin/other"); got != otherTip {
		t.Errorf("origin/other = %s, want %s", got, otherTip)
	}
	if out := mustRun(t, r, "tag", "--list"); out != "" {
		t.Errorf("tags fetched: %q", out)
	}
}

func TestFetchBranchWithoutConfiguredRefspec(t *testing.T) {
	t.Parallel()
	r, bare := pushedRepo(t)
	mustRun(t, r, "config", "--unset-all", "remote.origin.fetch")
	tip := advanceRemote(t, bare, "main", 1)
	if err := r.FetchBranch(context.Background(), "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, r, "rev-parse", "refs/remotes/origin/main"); got != tip {
		t.Errorf("origin/main = %s, want %s", got, tip)
	}
}

func TestFetchBranchAfterForceMove(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, bare := pushedRepo(t)
	advanceRemote(t, bare, "main", 2)
	if err := r.FetchBranch(ctx, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	first := mustRun(t, bare, "rev-parse", "main~2")
	mustRun(t, bare, "update-ref", "refs/heads/main", first)
	other := Repo{Dir: t.TempDir()}
	mustRun(t, other, "clone", "--quiet", bare.Dir, ".")
	tip := commitFile(t, other, "rewrite.txt", "x\n", "rewritten")
	mustRun(t, other, "push", "--quiet", "origin", "main")
	if err := r.FetchBranch(ctx, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, r, "rev-parse", "refs/remotes/origin/main"); got != tip {
		t.Errorf("origin/main = %s, want %s", got, tip)
	}
	mustRun(t, bare, "update-ref", "refs/heads/main", first)
	if err := r.FetchBranch(ctx, "origin", "main"); err != nil {
		t.Fatalf("non-fast-forward fetch: %v", err)
	}
	if got := mustRun(t, r, "rev-parse", "refs/remotes/origin/main"); got != first {
		t.Errorf("origin/main = %s, want %s", got, first)
	}
}

func TestFetchBranchFailures(t *testing.T) {
	t.Parallel()
	r, _ := pushedRepo(t)
	notRepo := t.TempDir()
	mustRun(t, r, "remote", "add", "broken", notRepo)
	for name, tc := range map[string]struct{ remote, branch string }{
		"unknown remote": {"nowhere", "main"},
		"not a repo":     {"broken", "main"},
		"missing branch": {"origin", "absent"},
	} {
		err := r.FetchBranch(context.Background(), tc.remote, tc.branch)
		var ge *Error
		if !errors.As(err, &ge) {
			t.Errorf("%s: err = %v, want *Error", name, err)
		}
	}
}

func TestFetchBranchRejectsEmptyArguments(t *testing.T) {
	t.Parallel()
	r := Repo{Dir: t.TempDir()}
	for _, tc := range []struct{ remote, branch string }{{"", "main"}, {"origin", ""}} {
		err := r.FetchBranch(context.Background(), tc.remote, tc.branch)
		var ge *Error
		if err == nil || errors.As(err, &ge) {
			t.Errorf("FetchBranch(%q, %q) = %v, want a plain error", tc.remote, tc.branch, err)
		}
	}
}

func TestFetchBranchCancelledContext(t *testing.T) {
	t.Parallel()
	r, _ := pushedRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := r.FetchBranch(ctx, "origin", "main"); err == nil {
		t.Error("want an error for a cancelled context")
	}
	if time.Since(start) > 5*time.Second {
		t.Error("cancelled fetch did not return promptly")
	}
}

func TestFetchBranchDisablesTerminalPromptOnlyForFetch(t *testing.T) { // allow-serial: sets environment variables with t.Setenv
	r, _ := pushedRepo(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shimDir := t.TempDir()
	log := filepath.Join(shimDir, "env.log")
	script := "#!/bin/sh\nprintf '%s %s\\n' \"$1\" \"${GIT_TERMINAL_PROMPT-unset}\" >> " + log + "\nexec " + realGit + " \"$@\"\n"
	if err := testexec.WriteFile(filepath.Join(shimDir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_TERMINAL_PROMPT", "")
	if err := os.Unsetenv("GIT_TERMINAL_PROMPT"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := r.FetchBranch(ctx, "origin", "main"); err != nil {
		t.Fatal(err)
	}
	mustRun(t, r, "status", "--porcelain")
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if !slices.Contains(lines, "fetch 0") {
		t.Errorf("fetch did not get GIT_TERMINAL_PROMPT=0: %q", lines)
	}
	if !slices.Contains(lines, "status unset") {
		t.Errorf("status env was altered: %q", lines)
	}
}

func TestCompareBase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, bare := pushedRepo(t)
	fetch := func() {
		t.Helper()
		if err := r.FetchBranch(ctx, "origin", "main"); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want BaseState, behind, ahead int) BaseStatus {
		t.Helper()
		st, err := r.CompareBase(ctx, "origin", "main")
		if err != nil {
			t.Fatal(err)
		}
		if st.State != want || st.Behind != behind || st.Ahead != ahead {
			t.Errorf("status = %+v, want %s behind %d ahead %d", st, want, behind, ahead)
		}
		if wl := mustRun(t, r, "rev-parse", "refs/heads/main"); st.Local != wl {
			t.Errorf("Local = %s, want %s", st.Local, wl)
		}
		if wr := mustRun(t, r, "rev-parse", "refs/remotes/origin/main"); st.Remote != wr {
			t.Errorf("Remote = %s, want %s", st.Remote, wr)
		}
		return st
	}
	fetch()
	if st := check(BaseCurrent, 0, 0); len(st.Local) != 40 {
		t.Errorf("Local is not a full hash: %q", st.Local)
	}
	advanceRemote(t, bare, "main", 3)
	fetch()
	check(BaseBehind, 3, 0)
	mustRun(t, r, "merge", "--quiet", "--ff-only", "origin/main")
	commitFile(t, r, "local1.txt", "l\n", "local 1")
	commitFile(t, r, "local2.txt", "l\n", "local 2")
	check(BaseAhead, 0, 2)
	advanceRemote(t, bare, "main", 1)
	fetch()
	check(BaseDiverged, 1, 2)
}

func TestCompareBaseMissingRefs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, _ := pushedRepo(t)
	if _, err := r.CompareBase(ctx, "origin", "absent"); !errors.Is(err, ErrNoLocalBase) {
		t.Errorf("missing local: err = %v, want ErrNoLocalBase", err)
	}
	mustRun(t, r, "branch", "local-only")
	_, err := r.CompareBase(ctx, "origin", "local-only")
	if err == nil || errors.Is(err, ErrNoLocalBase) || !strings.Contains(err.Error(), "never fetched") {
		t.Errorf("missing remote-tracking ref: err = %v", err)
	}
}

// ffFixture returns a pushed repo whose origin/main is n commits ahead of
// local main, with a feature branch checked out when onFeature is set.
func ffFixture(t *testing.T, n int, onFeature bool) (Repo, Repo, string) {
	t.Helper()
	r, bare := pushedRepo(t)
	tip := advanceRemote(t, bare, "main", n)
	if err := r.FetchBranch(context.Background(), "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if onFeature {
		mustRun(t, r, "switch", "--quiet", "-c", "feature")
	}
	return r, bare, tip
}

func TestFastForwardBranchNotCheckedOut(t *testing.T) {
	t.Parallel()
	r, _, tip := ffFixture(t, 2, true)
	write(t, r.Dir, "README.md", "dirty\n")
	headBefore := mustRun(t, r, "rev-parse", "HEAD")
	statusBefore := mustRun(t, r, "status", "--porcelain")
	if err := r.FastForwardBranch(context.Background(), "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, r, "rev-parse", "main"); got != tip {
		t.Errorf("main = %s, want %s", got, tip)
	}
	if got := mustRun(t, r, "rev-parse", "HEAD"); got != headBefore {
		t.Errorf("HEAD moved to %s", got)
	}
	if got := mustRun(t, r, "symbolic-ref", "--short", "HEAD"); got != "feature" {
		t.Errorf("checked-out branch = %s", got)
	}
	if got := mustRun(t, r, "status", "--porcelain"); got != statusBefore {
		t.Errorf("status changed: %q, was %q", got, statusBefore)
	}
}

func TestFastForwardBranchCheckedOutClean(t *testing.T) {
	t.Parallel()
	r, _, tip := ffFixture(t, 2, false)
	if err := r.FastForwardBranch(context.Background(), "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, r, "rev-parse", "HEAD"); got != tip {
		t.Errorf("HEAD = %s, want %s", got, tip)
	}
	if _, err := os.Stat(filepath.Join(r.Dir, "remote-0.txt")); err != nil {
		t.Errorf("work tree not updated: %v", err)
	}
}

func TestFastForwardBranchCheckedOutDirty(t *testing.T) {
	t.Parallel()
	r, _, _ := ffFixture(t, 1, false)
	write(t, r.Dir, "wip.txt", "wip\n")
	before := mustRun(t, r, "rev-parse", "main")
	err := r.FastForwardBranch(context.Background(), "origin", "main")
	if err == nil || !strings.Contains(err.Error(), "wip.txt") {
		t.Fatalf("err = %v, want a refusal naming wip.txt", err)
	}
	if got := mustRun(t, r, "rev-parse", "main"); got != before {
		t.Errorf("main moved to %s", got)
	}
	if b, _ := os.ReadFile(filepath.Join(r.Dir, "wip.txt")); string(b) != "wip\n" {
		t.Errorf("work tree file changed: %q", b)
	}
}

func TestFastForwardBranchIgnoresExcludedChanges(t *testing.T) {
	t.Parallel()
	r, _, tip := ffFixture(t, 1, false)
	r.Exclude = ".ralph"
	write(t, r.Dir, ".ralph/state.txt", "x\n")
	if err := r.FastForwardBranch(context.Background(), "origin", "main"); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, r, "rev-parse", "main"); got != tip {
		t.Errorf("main = %s, want %s", got, tip)
	}
}

func TestFastForwardBranchDiverged(t *testing.T) {
	t.Parallel()
	for _, checkedOut := range []bool{true, false} {
		r, _, _ := ffFixture(t, 1, !checkedOut)
		mustRun(t, r, "switch", "--quiet", "main")
		commitFile(t, r, "local.txt", "l\n", "local commit")
		if !checkedOut {
			mustRun(t, r, "switch", "--quiet", "feature")
		}
		before := mustRun(t, r, "rev-parse", "main")
		if err := r.FastForwardBranch(context.Background(), "origin", "main"); err == nil {
			t.Errorf("checkedOut=%t: want an error for a diverged branch", checkedOut)
		}
		if got := mustRun(t, r, "rev-parse", "main"); got != before {
			t.Errorf("checkedOut=%t: main moved to %s", checkedOut, got)
		}
	}
}

func TestFastForwardBranchCheckedOutInAnotherWorktree(t *testing.T) {
	t.Parallel()
	r, _, _ := ffFixture(t, 1, true)
	wt := filepath.Join(t.TempDir(), "wt")
	mustRun(t, r, "worktree", "add", "--quiet", wt, "main")
	before := mustRun(t, r, "rev-parse", "main")
	err := r.FastForwardBranch(context.Background(), "origin", "main")
	var ge *Error
	if !errors.As(err, &ge) {
		t.Fatalf("err = %v, want *Error", err)
	}
	if got := mustRun(t, r, "rev-parse", "main"); got != before {
		t.Errorf("main moved to %s", got)
	}
}

func TestFastForwardBranchCurrentAndAhead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, _ := pushedRepo(t)
	if err := r.FastForwardBranch(ctx, "origin", "main"); err != nil {
		t.Fatalf("current: %v", err)
	}
	commitFile(t, r, "ahead.txt", "a\n", "ahead")
	before := mustRun(t, r, "rev-parse", "main")
	if err := r.FastForwardBranch(ctx, "origin", "main"); err != nil {
		t.Fatalf("ahead: %v", err)
	}
	if got := mustRun(t, r, "rev-parse", "main"); got != before {
		t.Errorf("main moved to %s", got)
	}
}

func TestFastForwardBranchMissingRefs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, _ := pushedRepo(t)
	mustRun(t, r, "update-ref", "-d", "refs/remotes/origin/main")
	if err := r.FastForwardBranch(ctx, "origin", "main"); err == nil {
		t.Error("want an error when the remote-tracking ref is missing")
	}
	mustRun(t, r, "fetch", "--quiet", "origin")
	if err := r.FastForwardBranch(ctx, "origin", "absent"); err == nil {
		t.Error("want an error when the local branch is missing")
	}
}

func TestRemoteURL(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRepo(t)
	const url = "https://git.example.test/acme/widget.git"
	mustRun(t, r, "remote", "add", "origin", url)
	mustRun(t, r, "config", "url.https://mirror.example.test/.insteadOf", "mirror:")
	mustRun(t, r, "remote", "add", "short", "mirror:acme/widget.git")
	mustRun(t, r, "config", "remote.nourl.fetch", "+refs/heads/*:refs/remotes/nourl/*")

	for remote, want := range map[string]string{"origin": url, "short": "https://mirror.example.test/acme/widget.git"} {
		if got, err := r.RemoteURL(ctx, remote); err != nil || got != want {
			t.Errorf("RemoteURL(%s) = %q, %v; want %q", remote, got, err, want)
		}
	}
	for _, remote := range []string{"missing", "nourl"} {
		if got, err := r.RemoteURL(ctx, remote); !errors.Is(err, ErrNoRemote) {
			t.Errorf("RemoteURL(%s) = %q, %v; want ErrNoRemote", remote, got, err)
		}
	}
}

func TestRemoteHead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRepo(t)
	newRemote(t, r)

	if got, err := r.RemoteHead(ctx, "origin"); err != nil || got != "" {
		t.Errorf("RemoteHead before it is known = %q, %v; want none", got, err)
	}
	mustRun(t, r, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/release/2")
	if got, err := r.RemoteHead(ctx, "origin"); err != nil || got != "release/2" {
		t.Errorf("RemoteHead = %q, %v; want release/2", got, err)
	}
}

func TestRemoteHasBranch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRepo(t)
	newRemote(t, r)
	mustRun(t, r, "push", "--quiet", "origin", "main:refs/heads/ralph/x", "main:refs/heads/nested/refs/heads/y")

	for branch, want := range map[string]bool{"ralph/x": true, "ralph": false, "x": false, "y": false} {
		if got, err := r.RemoteHasBranch(ctx, "origin", branch); err != nil || got != want {
			t.Errorf("RemoteHasBranch(%q) = %v, %v; want %v", branch, got, err, want)
		}
	}
	if _, err := r.RemoteHasBranch(ctx, "nowhere", "ralph/x"); err == nil {
		t.Error("an unknown remote succeeded")
	}
}

func TestPushUnattendedSaysWhyARefWasRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRepo(t)
	newRemote(t, r)
	if err := r.CreateBranch(ctx, "ralph/x", "main"); err != nil {
		t.Fatal(err)
	}
	addCommit(t, r, "x.txt")
	if _, err := r.PushUnattended(ctx, "origin", "ralph/x"); err != nil {
		t.Fatal(err)
	}
	mustRun(t, r, "reset", "--quiet", "--hard", "HEAD~1")
	addCommit(t, r, "other.txt")

	_, err := r.PushUnattended(ctx, "origin", "ralph/x")

	var ge *Error
	if !errors.As(err, &ge) || !strings.Contains(ge.Msg, "[rejected]") {
		t.Errorf("err = %v, want git's rejection", err)
	}
}

func TestPushErrorHidesURLSecrets(t *testing.T) {
	t.Parallel()
	r := newRepo(t)

	_, err := r.PushUnattended(context.Background(), "https://bot:s3cret@127.0.0.1:1/x.git?token=t0ken", "main")

	if err == nil {
		t.Fatal("the push succeeded")
	}
	if msg := err.Error(); strings.Contains(msg, "s3cret") || strings.Contains(msg, "t0ken") || !strings.Contains(msg, "[redacted]@127.0.0.1") {
		t.Errorf("err = %s", msg)
	}
}

func TestRedactURLs(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"fatal: unable to access 'https://u:p@ss@host/r.git/': refused": "fatal: unable to access 'https://[redacted]@host/r.git/': refused",
		"ssh://token@host:22/r":                       "ssh://[redacted]@host:22/r",
		"'https://host/r?access_token=abc' not found": "'https://host/r?[redacted]' not found",
		"https://host/r, ask admin@example.com":       "https://host/r, ask admin@example.com",
		"git@host:owner/r.git":                        "git@host:owner/r.git",
	} {
		if got := redactURLs(in); got != want {
			t.Errorf("redactURLs(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPushedTo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRepo(t)
	newRemote(t, r)
	if err := r.CreateBranch(ctx, "ralph/x", "main"); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		if got, err := r.PushedTo(ctx, "origin", "ralph/x"); err != nil || got != want {
			t.Errorf("PushedTo = %v, %v; want %v", got, err, want)
		}
	}
	check(false)
	// Upstream of another branch, as branch.autoSetupMerge leaves it.
	mustRun(t, r, "config", "branch.ralph/x.remote", "origin")
	mustRun(t, r, "config", "branch.ralph/x.merge", "refs/heads/main")
	check(false)
	if _, err := r.Push(ctx, "origin", "ralph/x"); err != nil {
		t.Fatal(err)
	}
	check(true)
}
