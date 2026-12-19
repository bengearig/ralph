package ci

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConventionsScript(t *testing.T) {
	t.Parallel()

	sleepCall := "time." + "Sleep("
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "check-test-conventions.sh"))
	if err != nil {
		t.Fatal(err)
	}
	header := "package x\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {\n"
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
			"x_test.go:6: time.Sleep in a test; poll for the condition with a deadline\n",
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
			"x_test.go:6: time.Sleep in a test; poll for the condition with a deadline\n",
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
				want = filepath.Join(dir, "x_test.go") + strings.TrimPrefix(tc.wantOut, "x_test.go")
			}
			if string(out) != want {
				t.Errorf("output = %q, want %q", out, want)
			}
		})
	}
}
