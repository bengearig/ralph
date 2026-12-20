package drift

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bengearig/ralph/internal/gittest"
)

// initialRepo is a repository on main with one commit, built once per test
// process.
var initialRepo = gittest.NewTemplate(func(t testing.TB, dir string) {
	gitCmd(t, dir, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", ".")
	gitCmd(t, dir, "commit", "--quiet", "-m", "initial")
})
