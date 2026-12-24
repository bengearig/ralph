package ci

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/testexec"
)

// runPostgresScript runs scripts/test-postgres.sh with only dir on the PATH.
func runPostgresScript(t *testing.T, dir string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "test-postgres.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	cmd := exec.CommandContext(t.Context(), "/bin/sh", append([]string{script}, args...)...)
	cmd.Env = []string{"PATH=" + dir}
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatal(err)
		}
		code = exitErr.ExitCode()
	}
	return out.String(), errOut.String(), code
}

func link(t *testing.T, dir, tool string) {
	t.Helper()
	path, err := exec.LookPath(tool)
	if err != nil {
		t.Skipf("%s is not on PATH", tool)
	}
	if err := os.Symlink(path, filepath.Join(dir, tool)); err != nil {
		t.Fatal(err)
	}
}

// fakeDocker is a docker that knows one container once it was run. It needs
// head on the PATH.
func fakeDocker(t *testing.T, info string) string {
	t.Helper()
	dir := t.TempDir()
	link(t, dir, "head")
	fake := `#!/bin/sh
echo "$*" >>'` + dir + `/calls'
case "$1" in
info) exit ` + info + ` ;;
container) [ -f '` + dir + `/made' ] ;;
run) : >'` + dir + `/made' && echo container-id ;;
start) echo "$2" ;;
port) echo 127.0.0.1:40000 ;;
esac
`
	if err := testexec.WriteFile(filepath.Join(dir, "docker"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPostgresScriptPrintsTheURLAndReusesTheContainer(t *testing.T) {
	t.Parallel()
	dir := fakeDocker(t, "0")
	const want = "postgres://postgres:ralph-test-secret@127.0.0.1:40000/postgres?sslmode=disable\n"
	for range 2 {
		out, stderr, code := runPostgresScript(t, dir)
		if code != 0 || out != want {
			t.Fatalf("code %d, output %q, stderr %q, want %q", code, out, stderr, want)
		}
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count("\n"+string(calls), "\nrun "); got != 1 {
		t.Errorf("ran %d containers, want 1:\n%s", got, calls)
	}
	if !strings.Contains(string(calls), "pgvector/pgvector:pg16") {
		t.Errorf("calls lack the image:\n%s", calls)
	}
}

func TestPostgresScriptErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		dir  func(t *testing.T) string
		args []string
		code int
		want string
	}{
		{"no docker", func(t *testing.T) string { return t.TempDir() }, nil, 1, "Docker is required"},
		{"docker not running", func(t *testing.T) string { return fakeDocker(t, "1") }, nil, 1, "Docker is unavailable"},
		{"unknown argument", func(t *testing.T) string { return t.TempDir() }, []string{"--bogus"}, 2, "unknown argument: --bogus"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := tc.dir(t)
			link(t, dir, "cat")
			out, stderr, code := runPostgresScript(t, dir, tc.args...)
			if code != tc.code {
				t.Errorf("code = %d, want %d; stderr %q", code, tc.code, stderr)
			}
			if out != "" || !strings.Contains(stderr, tc.want) {
				t.Errorf("output %q, stderr %q, want %q on stderr only", out, stderr, tc.want)
			}
		})
	}
}
