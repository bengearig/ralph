package ci

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/bengearig/ralph/internal/migrate/migratetest"
)

type fixtureOptions struct {
	unseeded bool
	// cards seeds card data, which the migration refuses.
	cards     bool
	version12 bool
	runs      bool
	// emptyConfig replaces the copied .ralph/config.yaml with an empty one,
	// for tests that do not exercise the repository's own configuration.
	emptyConfig bool
}

type cutoverFixture struct {
	repo string
	env  []string
}

type scriptResult struct {
	stdout string
	stderr string
	code   int
}

var (
	builtBinary     string
	builtBinaryErr  error
	buildBinaryOnce sync.Once
)

func skipCutoverTest(t testing.TB) {
	t.Helper()
	if testing.Short() {
		t.Skip("cutover tests build and run the binary")
	}
	if runtime.GOOS == "windows" {
		t.Skip("cutover tests need a POSIX shell")
	}
	for _, tool := range []string{"sh", "git", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found", tool)
		}
	}
}

// newBinary builds cmd/ralph once per test binary.
func newBinary(t *testing.T) string {
	t.Helper()
	buildBinaryOnce.Do(func() {
		dir, err := os.MkdirTemp("", "ralph-cutover-bin-")
		if err != nil {
			builtBinaryErr = err
			return
		}
		path := filepath.Join(dir, "ralph")
		cmd := exec.CommandContext(context.Background(), "go", "build", "-o", path, "./cmd/ralph")
		cmd.Dir = repoRoot(t)
		if out, err := cmd.CombinedOutput(); err != nil {
			builtBinaryErr = fmt.Errorf("go build: %w\n%s", err, out)
			return
		}
		builtBinary = path
	})
	if builtBinaryErr != nil {
		t.Fatal(builtBinaryErr)
	}
	return builtBinary
}

func copyFile(t testing.TB, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
}

func newCutoverFixture(t *testing.T, opts fixtureOptions) *cutoverFixture {
	t.Helper()
	root := repoRoot(t)
	repo := t.TempDir()
	f := &cutoverFixture{
		repo: repo,
		env: []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + t.TempDir(),
			"XDG_CONFIG_HOME=" + t.TempDir(),
			"GIT_CONFIG_NOSYSTEM=1",
			"LC_ALL=C",
		},
	}

	tracked := []string{".gitignore", ".mcp.json", ".claude/settings.json", "CLAUDE.md", ".ralph/config.yaml"}
	commands, err := filepath.Glob(filepath.Join(root, ".claude", "commands", "ralph", "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range commands {
		rel, err := filepath.Rel(root, c)
		if err != nil {
			t.Fatal(err)
		}
		tracked = append(tracked, rel)
	}
	for _, rel := range tracked {
		copyFile(t, filepath.Join(root, rel), filepath.Join(repo, rel))
	}

	if opts.emptyConfig {
		if err := os.WriteFile(filepath.Join(repo, ".ralph", "config.yaml"), []byte("# empty\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	seed := migratetest.SeedPlan
	switch {
	case opts.unseeded:
		seed = migratetest.SeedNone
	case opts.cards:
		seed = migratetest.SeedPlanWithCards
	}
	dbPath := migratetest.PoCDatabase(t, seed)
	if opts.version12 {
		dropSchemaVersion(t, dbPath, 13)
	}
	copyFile(t, dbPath, filepath.Join(repo, ".ralph", "ralph.db"))

	if opts.runs {
		runs := filepath.Join(repo, ".ralph", "runs", "T-1")
		if err := os.MkdirAll(runs, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runs, "log.txt"), []byte("iteration 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	f.git(t, "init", "--quiet")
	f.git(t, "config", "user.name", "Cutover Test")
	f.git(t, "config", "user.email", "cutover@example.invalid")
	f.git(t, "config", "commit.gpgsign", "false")
	f.git(t, "add", "--all")
	f.git(t, "commit", "--quiet", "--message", "fixture")
	return f
}

func dropSchemaVersion(t testing.TB, path string, version int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := db.ExecContext(t.Context(), "DELETE FROM schema_migrations WHERE version = ?", version); err != nil {
		t.Fatal(err)
	}
}

func (f *cutoverFixture) git(t testing.TB, args ...string) string {
	t.Helper()
	res := f.run(t, f.repo, "git", args...)
	if res.code != 0 {
		t.Fatalf("git %s: exit %d\n%s%s", strings.Join(args, " "), res.code, res.stdout, res.stderr)
	}
	return res.stdout
}

// run executes name with the fixture's clean environment.
func (f *cutoverFixture) run(t testing.TB, dir, name string, args ...string) scriptResult {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Dir = dir
	cmd.Env = f.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	res := scriptResult{}
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("%s: %v", name, err)
		}
		res.code = exitErr.ExitCode()
	}
	res.stdout = stdout.String()
	res.stderr = stderr.String()
	return res
}

// runScript runs a script under sh from the fixture's repository.
func (f *cutoverFixture) runScript(t testing.TB, script string, args ...string) scriptResult {
	t.Helper()
	return f.run(t, f.repo, "sh", append([]string{script}, args...)...)
}

// digest lists every file under dir, except .git, with its sha256.
func digest(t testing.TB, dir string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == ".git" {
			return filepath.SkipDir
		}
		switch {
		case d.IsDir():
			lines = append(lines, rel+"/")
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			lines = append(lines, rel+" -> "+target)
		default:
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer func() { _ = file.Close() }()
			h := sha256.New()
			if _, err := io.Copy(h, file); err != nil {
				return err
			}
			lines = append(lines, fmt.Sprintf("%s %x", rel, h.Sum(nil)))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}
