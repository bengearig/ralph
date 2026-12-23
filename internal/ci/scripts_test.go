package ci

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/testexec"
)

func TestConventionsScript(t *testing.T) {
	t.Parallel()

	sleepCall := "time." + "Sleep("
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "check-test-conventions.sh"))
	if err != nil {
		t.Fatal(err)
	}
	head := "package x\n\nimport \"testing\"\n\n"
	header := head + "func TestX(t *testing.T) {\n\tt.Parallel()\n"
	noParallel := head + "func TestX(t *testing.T) {\n"
	parallelMsg := "x_test.go:5: test does not call t.Parallel() first; call it, or mark the func line with // allow-serial: <reason>\n"
	sleepLine := "\t" + sleepCall + "10 * time.Millisecond)"

	tests := []struct {
		name     string
		body     string
		wantCode int
		wantOut  string
	}{
		{"clean", header + "}\n", 0, ""},
		{
			"sleep",
			header + sleepLine + "\n}\n",
			1,
			"x_test.go:7: time.Sleep in a test; poll for the condition with a deadline\n",
		},
		{
			"allowed",
			header + sleepLine + " // allow-sleep: waiting on the file system clock\n}\n",
			0,
			"",
		},
		{
			"allow without reason",
			header + sleepLine + " // allow-sleep:\n}\n",
			1,
			"x_test.go:7: time.Sleep in a test; poll for the condition with a deadline\n",
		},
		{"parallel next line", noParallel[:len(noParallel)-1] + "\n\tt.Parallel()\n}\n", 0, ""},
		{"not parallel", noParallel + "}\n", 1, parallelMsg},
		{
			"allow serial",
			head + "func TestX(t *testing.T) { // allow-serial: shares a package hook\n}\n",
			0,
			"",
		},
		{"allow serial without reason", head + "func TestX(t *testing.T) { // allow-serial:\n}\n", 1, parallelMsg},
		{
			"TestMain and helper",
			head + "func TestMain(m *testing.M) {\n}\n\nfunc helper(t *testing.T) {\n}\n\nfunc TestY(t *testing.T) {\n\tt.Parallel()\n}\n",
			0,
			"",
		},
		{
			"sleep and parallel",
			noParallel + sleepLine + "\n}\n",
			1,
			parallelMsg + "x_test.go:6: time.Sleep in a test; poll for the condition with a deadline\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "x_test.go"), []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			out, err := exec.CommandContext(t.Context(), "sh", script, dir).CombinedOutput()
			code := 0
			if err != nil {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					t.Fatal(err)
				}
				code = exitErr.ExitCode()
			}
			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d; output:\n%s", code, tc.wantCode, out)
			}
			want := ""
			if tc.wantOut != "" {
				want = strings.ReplaceAll(tc.wantOut, "x_test.go", filepath.Join(dir, "x_test.go"))
			}
			if string(out) != want {
				t.Errorf("output = %q, want %q", out, want)
			}
		})
	}
}

const fakeGoJSON = `{"Action":"pass","Package":"example.com/a","Test":"TestA","Elapsed":0.5}
{"Action":"pass","Package":"example.com/a","Elapsed":0.6}
`

// runSlowestTests runs the script with a fake go on PATH and returns the
// output, the exit code and the arguments the fake go received.
func runSlowestTests(t *testing.T, goExit int, args ...string) (string, int, string) {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not on PATH")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "slowest-tests.sh"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	fake := "#!/bin/sh\necho \"$*\" >>'" + argsFile + "'\ncat <<'EOF'\n" + fakeGoJSON + "EOF\nexit " + strconv.Itoa(goExit) + "\n"
	if err := testexec.WriteFile(filepath.Join(dir, "go"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sh", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "TMPDIR="+dir)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatal(err)
		}
		code = exitErr.ExitCode()
	}
	recorded, _ := os.ReadFile(argsFile)
	return string(out), code, string(recorded)
}

func TestSlowestTestsRaceFlag(t *testing.T) {
	t.Parallel()

	_, code, withRace := runSlowestTests(t, 0, "--race")
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(withRace, "-race") {
		t.Errorf("go arguments %q lack -race with --race", withRace)
	}
	_, code, without := runSlowestTests(t, 0)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if strings.Contains(without, "-race") {
		t.Errorf("go arguments %q contain -race without --race", without)
	}
}

func TestSlowestTestsPrintsTotalWall(t *testing.T) {
	t.Parallel()

	out, code, _ := runSlowestTests(t, 0)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; output:\n%s", code, out)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	last := lines[len(lines)-1]
	if !regexp.MustCompile(`^Total wall: [0-9]+s$`).MatchString(last) {
		t.Errorf("last line = %q, want Total wall: Ns; output:\n%s", last, out)
	}
}

func TestSlowestTestsKeepsExitStatus(t *testing.T) {
	t.Parallel()

	out, code, _ := runSlowestTests(t, 1)
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	for _, want := range []string{"Packages by elapsed time:", "Slowest 15 tests:", "example.com/a", "TestA", "Total wall: "} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestSlowestTestsUnknownFlag(t *testing.T) {
	t.Parallel()

	out, code, _ := runSlowestTests(t, 0, "--bogus")
	if code != 2 {
		t.Errorf("exit code = %d, want 2; output:\n%s", code, out)
	}
	if !strings.Contains(out, "usage:") {
		t.Errorf("output lacks usage:\n%s", out)
	}
}
