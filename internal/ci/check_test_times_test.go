package ci

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func checkTimesScript(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not on PATH")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "check-test-times.sh"))
	if err != nil {
		t.Fatal(err)
	}
	return script
}

func timesJSON(entries ...string) string {
	var b strings.Builder
	for _, e := range entries {
		var pkg, test string
		var secs float64
		if _, err := fmt.Sscanf(e, "%s %s %g", &pkg, &test, &secs); err != nil {
			panic(err)
		}
		fmt.Fprintf(&b, "{\"Action\":\"output\",\"Package\":%q,\"Test\":%q,\"Output\":\"x\\n\"}\n", pkg, test)
		fmt.Fprintf(&b, "{\"Action\":\"pass\",\"Package\":%q,\"Test\":%q,\"Elapsed\":%g}\n", pkg, test, secs)
	}
	b.WriteString("{\"Action\":\"pass\",\"Package\":\"example.com/m/a\",\"Elapsed\":99}\n")
	return b.String()
}

func runCheckTimes(t *testing.T, script, stdin string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), script, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

func writeTimesFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCheckTestTimesPasses(t *testing.T) {
	t.Parallel()
	script := checkTimesScript(t)
	empty := writeTimesFile(t, "allow", "")
	out, _, code := runCheckTimes(t, script, timesJSON("example.com/m/a TestA 1.5", "example.com/m/a TestB 9.99"), "-l", "10", "-a", empty)
	if code != 0 || out != "" {
		t.Fatalf("code %d, output %q", code, out)
	}
}

func TestCheckTestTimesFailsOverLimit(t *testing.T) {
	t.Parallel()
	script := checkTimesScript(t)
	empty := writeTimesFile(t, "allow", "")
	out, _, code := runCheckTimes(t, script, timesJSON("example.com/m/a TestA 1", "example.com/m/a TestSlow 12.345"), "-l", "10", "-a", empty)
	want := "example.com/m/a TestSlow took 12.35s, over the 10s limit\n"
	if code != 1 || out != want {
		t.Fatalf("code %d, output %q, want %q", code, out, want)
	}
}

func TestCheckTestTimesIgnoresSubtests(t *testing.T) {
	t.Parallel()
	script := checkTimesScript(t)
	empty := writeTimesFile(t, "allow", "")
	out, _, code := runCheckTimes(t, script, timesJSON("example.com/m/a TestA/sub 30"), "-a", empty)
	if code != 0 || out != "" {
		t.Fatalf("code %d, output %q", code, out)
	}
}

func TestCheckTestTimesAllowlisted(t *testing.T) {
	t.Parallel()
	script := checkTimesScript(t)
	allow := writeTimesFile(t, "allow", "# comment\n\nm/a TestSlow needs a real build\nm/zzz TestNone unused entry\n")
	input := timesJSON("example.com/m/a TestSlow 12", "example.com/m/b TestSlow 13")
	out, _, code := runCheckTimes(t, script, input, "-l", "10", "-a", allow)
	want := "example.com/m/b TestSlow took 13.00s, over the 10s limit\n"
	if code != 1 || out != want {
		t.Fatalf("code %d, output %q, want %q", code, out, want)
	}
	out, _, code = runCheckTimes(t, script, timesJSON("example.com/m/a TestSlow 12"), "-l", "10", "-a", allow)
	if code != 0 || out != "" {
		t.Fatalf("code %d, output %q", code, out)
	}
}

func TestCheckTestTimesAllowlistNeedsReason(t *testing.T) {
	t.Parallel()
	script := checkTimesScript(t)
	allow := writeTimesFile(t, "allow", "# comment\nm/a TestSlow\n")
	_, stderr, code := runCheckTimes(t, script, timesJSON("example.com/m/a TestSlow 12"), "-a", allow)
	if code != 2 || !strings.Contains(stderr, allow+":2:") {
		t.Fatalf("code %d, stderr %q", code, stderr)
	}
}

func TestCheckTestTimesReadsStdin(t *testing.T) {
	t.Parallel()
	script := checkTimesScript(t)
	empty := writeTimesFile(t, "allow", "")
	input := timesJSON("example.com/m/a TestSlow 11")
	_, _, stdinCode := runCheckTimes(t, script, input, "-l", "10", "-a", empty)
	file := writeTimesFile(t, "test.json", input)
	_, _, fileCode := runCheckTimes(t, script, "", "-l", "10", "-a", empty, file)
	if stdinCode != 1 || fileCode != 1 {
		t.Fatalf("stdin code %d, file code %d", stdinCode, fileCode)
	}
}

func TestCheckTestTimesLimitFlag(t *testing.T) {
	t.Parallel()
	script := checkTimesScript(t)
	empty := writeTimesFile(t, "allow", "")
	out, _, code := runCheckTimes(t, script, timesJSON("example.com/m/a TestA 2"), "-l", "1", "-a", empty)
	want := "example.com/m/a TestA took 2.00s, over the 1s limit\n"
	if code != 1 || out != want {
		t.Fatalf("code %d, output %q, want %q", code, out, want)
	}
	_, _, code = runCheckTimes(t, script, timesJSON("example.com/m/a TestA 2"), "-l", "2.5", "-a", empty)
	if code != 0 {
		t.Fatalf("fractional limit: code %d", code)
	}
}

func TestCheckTestTimesBadArguments(t *testing.T) {
	t.Parallel()
	script := checkTimesScript(t)
	empty := writeTimesFile(t, "allow", "")
	tests := []struct {
		name string
		args []string
	}{
		{"unknown flag", []string{"-x"}},
		{"non-numeric limit", []string{"-l", "fast", "-a", empty}},
		{"missing file", []string{"-a", empty, filepath.Join(t.TempDir(), "absent.json")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, stderr, code := runCheckTimes(t, script, "", tt.args...)
			if code != 2 || !strings.Contains(stderr, "usage:") {
				t.Fatalf("code %d, stderr %q", code, stderr)
			}
		})
	}
}

func TestCheckTestTimesDefaultAllowlistParses(t *testing.T) {
	t.Parallel()
	script := checkTimesScript(t)
	out, stderr, code := runCheckTimes(t, script, "")
	if code != 0 || out != "" {
		t.Fatalf("code %d, output %q, stderr %q", code, out, stderr)
	}
}

func TestCIWorkflowGuardsTestTimes(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	start := strings.Index(text, "\n  test:")
	if start < 0 {
		t.Fatal("no test job")
	}
	job := text[start+1:]
	if end := strings.Index(job, "\n\n"); end >= 0 {
		job = job[:end]
	}
	for _, want := range []string{"go test -race -count=1 -json", "scripts/check-test-times.sh"} {
		if !strings.Contains(job, want) {
			t.Errorf("test job lacks %q", want)
		}
	}
}

func TestCheckTestTimesDefaultLimit(t *testing.T) {
	t.Parallel()
	script := checkTimesScript(t)
	empty := writeTimesFile(t, "allow", "")
	out, _, code := runCheckTimes(t, script, timesJSON("example.com/m/a TestA 71", "example.com/m/a TestSlow 73"), "-a", empty)
	want := "example.com/m/a TestSlow took 73.00s, over the 72s limit\n"
	if code != 1 || out != want {
		t.Fatalf("code %d, output %q, want %q", code, out, want)
	}
}
