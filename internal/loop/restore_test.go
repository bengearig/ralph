package loop

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/git"
	"github.com/bengearig/ralph/internal/gittest"
)

func gitCmd(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// readmeRepo is a repository on main with one commit.
var readmeRepo = gittest.NewTemplate(func(t testing.TB, dir string) {
	gitCmd(t, dir, "init", "--quiet", "--initial-branch=main")
	commitFile(t, dir, "README.md")
})

// newRepo creates a repository on main with one commit.
func newRepo(t *testing.T) git.Repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	return git.Repo{Dir: readmeRepo.Restore(t), Exclude: ".ralph"}
}

func commitFile(t testing.TB, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", name)
	gitCmd(t, dir, "commit", "--quiet", "-m", "add "+name)
}

func currentBranch(t *testing.T, dir string) string {
	t.Helper()
	return gitCmd(t, dir, "branch", "--show-current")
}

const testMilestoneBranch = "ralph/oidc-login"

func TestRestoreStartReturnsToBranch(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	start, ok := readStart(t.Context(), repo)
	if !ok || start.branch != "main" || start.commit == "" {
		t.Fatalf("readStart = %+v, %v", start, ok)
	}
	gitCmd(t, repo.Dir, "switch", "--quiet", "-c", testMilestoneBranch)
	var out bytes.Buffer
	restoreStart(t.Context(), repo, start, testMilestoneBranch, feed{w: &out})
	if b := currentBranch(t, repo.Dir); b != "main" {
		t.Errorf("branch = %q, want main", b)
	}
	if out.String() != "returned to main\n" {
		t.Errorf("feed = %q", out.String())
	}
}

func TestRestoreStartOnMilestoneBranchSwitchesNothing(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	gitCmd(t, repo.Dir, "switch", "--quiet", "-c", testMilestoneBranch)
	start, ok := readStart(t.Context(), repo)
	if !ok || start.branch != testMilestoneBranch {
		t.Fatalf("readStart = %+v, %v", start, ok)
	}
	gitCmd(t, repo.Dir, "switch", "--quiet", "-c", "other")
	var out bytes.Buffer
	restoreStart(t.Context(), repo, start, testMilestoneBranch, feed{w: &out})
	if b := currentBranch(t, repo.Dir); b != "other" {
		t.Errorf("branch = %q, want other", b)
	}
	if out.Len() != 0 {
		t.Errorf("feed = %q", out.String())
	}
}

func TestRestoreStartLeavesDirtyTreeWithMessage(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	start, _ := readStart(t.Context(), repo)
	gitCmd(t, repo.Dir, "switch", "--quiet", "-c", testMilestoneBranch)
	if err := os.WriteFile(filepath.Join(repo.Dir, "scratch.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	restoreStart(t.Context(), repo, start, "other-milestone", feed{w: &out})
	if b := currentBranch(t, repo.Dir); b != testMilestoneBranch {
		t.Errorf("branch = %q, want it left on %s", b, testMilestoneBranch)
	}
	want := "! left on " + testMilestoneBranch + ": uncommitted changes remain (switch back to main yourself)\n"
	if out.String() != want {
		t.Errorf("feed = %q, want %q", out.String(), want)
	}
}

func TestRestoreStartDeletedBranchUsesCommit(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	gitCmd(t, repo.Dir, "switch", "--quiet", "-c", "temp")
	start, _ := readStart(t.Context(), repo)
	gitCmd(t, repo.Dir, "switch", "--quiet", "-c", testMilestoneBranch)
	gitCmd(t, repo.Dir, "branch", "--quiet", "-D", "temp")
	var out bytes.Buffer
	restoreStart(t.Context(), repo, start, testMilestoneBranch, feed{w: &out})
	if b := currentBranch(t, repo.Dir); b != "" {
		t.Errorf("branch = %q, want detached", b)
	}
	if head := gitCmd(t, repo.Dir, "rev-parse", "HEAD"); head != start.commit {
		t.Errorf("HEAD = %s, want %s", head, start.commit)
	}
	if want := "returned to temp\n"; out.String() != want {
		t.Errorf("feed = %q, want %q", out.String(), want)
	}
}

func TestRestoreStartMissingBranchAndCommit(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	gitCmd(t, repo.Dir, "switch", "--quiet", "-c", testMilestoneBranch)
	start := startState{branch: "gone", commit: strings.Repeat("ab", 20)}
	var out bytes.Buffer
	restoreStart(t.Context(), repo, start, testMilestoneBranch, feed{w: &out})
	if b := currentBranch(t, repo.Dir); b != testMilestoneBranch {
		t.Errorf("branch = %q, want unmoved", b)
	}
	if want := "! could not return to gone: it no longer exists\n"; out.String() != want {
		t.Errorf("feed = %q, want %q", out.String(), want)
	}
}
