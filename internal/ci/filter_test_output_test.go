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

	"go.yaml.in/yaml/v3"
)

func requireJQ(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not on PATH")
	}
}

func repoScripts(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "scripts"))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

type testEvent struct {
	action, pkg, test, output string
}

func eventsJSON(events ...testEvent) string {
	var b strings.Builder
	for _, e := range events {
		fmt.Fprintf(&b, "{\"Action\":%q,\"Package\":%q", e.action, e.pkg)
		if e.test != "" {
			fmt.Fprintf(&b, ",\"Test\":%q", e.test)
		}
		if e.action == "output" {
			fmt.Fprintf(&b, ",\"Output\":%q", e.output)
		}
		b.WriteString("}\n")
	}
	return b.String()
}

func out(pkg, test, text string) testEvent { return testEvent{"output", pkg, test, text} }

func passingTest(pkg, test string) []testEvent {
	return []testEvent{
		{"run", pkg, test, ""},
		out(pkg, test, "=== RUN   "+test+"\n"),
		out(pkg, test, "=== PAUSE "+test+"\n"),
		out(pkg, test, "=== CONT  "+test+"\n"),
		out(pkg, test, "--- PASS: "+test+" (0.00s)\n"),
		{"pass", pkg, test, ""},
	}
}

func runFilter(t *testing.T, stdin string, args ...string) (string, string, int) {
	t.Helper()
	requireJQ(t)
	cmd := exec.CommandContext(t.Context(), filepath.Join(repoScripts(t), "filter-test-output.sh"), args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

func TestFilterTestOutputPassingRun(t *testing.T) {
	t.Parallel()
	var ev []testEvent
	for _, pkg := range []string{"example.com/m/a", "example.com/m/b"} {
		ev = append(ev, passingTest(pkg, "TestOne")...)
		ev = append(ev, passingTest(pkg, "TestOne/sub")...)
		ev = append(ev,
			out(pkg, "", "PASS\n"),
			out(pkg, "", "ok  \t"+pkg+"\t0.5s\n"),
			testEvent{"pass", pkg, "", ""},
		)
	}
	got, _, code := runFilter(t, eventsJSON(ev...))
	want := "ok  \texample.com/m/a\t0.5s\nok  \texample.com/m/b\t0.5s\n"
	if code != 0 || got != want {
		t.Fatalf("code %d, output %q, want %q", code, got, want)
	}
}

func TestFilterTestOutputFailedTest(t *testing.T) {
	t.Parallel()
	const pkg = "example.com/m/a"
	ev := []testEvent{
		{"run", pkg, "TestGood", ""},
		out(pkg, "TestGood", "=== RUN   TestGood\n"),
		{"run", pkg, "TestBad", ""},
		out(pkg, "TestBad", "=== RUN   TestBad\n"),
		{"run", pkg, "TestBad/inner", ""},
		out(pkg, "TestBad/inner", "=== RUN   TestBad/inner\n"),
		out(pkg, "TestGood", "--- PASS: TestGood (0.00s)\n"),
		{"pass", pkg, "TestGood", ""},
		out(pkg, "TestBad/inner", "    x_test.go:9: boom\n"),
		out(pkg, "TestBad/inner", "    --- FAIL: TestBad/inner (0.00s)\n"),
		{"fail", pkg, "TestBad/inner", ""},
		out(pkg, "TestBad", "--- FAIL: TestBad (0.00s)\n"),
		{"fail", pkg, "TestBad", ""},
		out(pkg, "", "FAIL\n"),
		out(pkg, "", "FAIL\t"+pkg+"\t0.1s\n"),
		{"fail", pkg, "", ""},
	}
	got, _, code := runFilter(t, eventsJSON(ev...))
	want := "=== RUN   TestBad\n=== RUN   TestBad/inner\n    x_test.go:9: boom\n" +
		"    --- FAIL: TestBad/inner (0.00s)\n--- FAIL: TestBad (0.00s)\nFAIL\n" +
		"FAIL\t" + pkg + "\t0.1s\n"
	if code != 0 || got != want {
		t.Fatalf("code %d, output %q, want %q", code, got, want)
	}
}

func TestFilterTestOutputPackageLevelOutput(t *testing.T) {
	t.Parallel()
	ev := []testEvent{
		out("example.com/m/build", "", "# example.com/m/build\nbuild.go:3:1: syntax error\n"),
		out("example.com/m/build", "", "FAIL\texample.com/m/build [build failed]\n"),
		out("example.com/m/crash", "", "panic: oops\n\ngoroutine 1 [running]:\n"),
		out("example.com/m/none", "", "?   \texample.com/m/none\t[no test files]\n"),
		{"run", "example.com/m/skip", "TestSkipped", ""},
		out("example.com/m/skip", "TestSkipped", "=== RUN   TestSkipped\n"),
		out("example.com/m/skip", "TestSkipped", "    s_test.go:4: not today\n"),
		out("example.com/m/skip", "TestSkipped", "--- SKIP: TestSkipped (0.00s)\n"),
		{"skip", "example.com/m/skip", "TestSkipped", ""},
	}
	got, _, code := runFilter(t, eventsJSON(ev...))
	want := "# example.com/m/build\nbuild.go:3:1: syntax error\n" +
		"FAIL\texample.com/m/build [build failed]\n" +
		"panic: oops\n\ngoroutine 1 [running]:\n" +
		"?   \texample.com/m/none\t[no test files]\n"
	if code != 0 || got != want {
		t.Fatalf("code %d, output %q, want %q", code, got, want)
	}
}

func TestFilterTestOutputInputs(t *testing.T) {
	t.Parallel()
	requireJQ(t)
	line := eventsJSON(out("example.com/m/a", "", "ok  \texample.com/m/a\t1s\n"))
	want := "ok  \texample.com/m/a\t1s\n"

	t.Run("stdin", func(t *testing.T) {
		t.Parallel()
		got, _, code := runFilter(t, line)
		if code != 0 || got != want {
			t.Fatalf("code %d, output %q", code, got)
		}
	})
	t.Run("file", func(t *testing.T) {
		t.Parallel()
		file := writeTimesFile(t, "test.json", line)
		got, _, code := runFilter(t, "", file)
		if code != 0 || got != want {
			t.Fatalf("code %d, output %q", code, got)
		}
	})
	t.Run("empty", func(t *testing.T) {
		t.Parallel()
		got, stderr, code := runFilter(t, "")
		if code != 0 || got != "" || stderr != "" {
			t.Fatalf("code %d, output %q, stderr %q", code, got, stderr)
		}
	})
	t.Run("invalid JSON", func(t *testing.T) {
		t.Parallel()
		got, stderr, code := runFilter(t, "{not json\n")
		if code != 1 || got != "" || !strings.Contains(stderr, "invalid") {
			t.Fatalf("code %d, output %q, stderr %q", code, got, stderr)
		}
	})
	t.Run("unknown option", func(t *testing.T) {
		t.Parallel()
		_, stderr, code := runFilter(t, "", "-x")
		if code != 2 || !strings.Contains(stderr, "usage:") {
			t.Fatalf("code %d, stderr %q", code, stderr)
		}
	})
	t.Run("missing file", func(t *testing.T) {
		t.Parallel()
		_, stderr, code := runFilter(t, "", filepath.Join(t.TempDir(), "absent.json"))
		if code != 2 || !strings.Contains(stderr, "usage:") {
			t.Fatalf("code %d, stderr %q", code, stderr)
		}
	})
	t.Run("help", func(t *testing.T) {
		t.Parallel()
		got, _, code := runFilter(t, "", "-h")
		if code != 0 || !strings.Contains(got, "usage:") {
			t.Fatalf("code %d, output %q", code, got)
		}
	})
}

func ciTestJob(t *testing.T) []workflowStep {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf workflowFile
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	return wf.Jobs["test"].Steps
}

func TestCIWorkflowTestStep(t *testing.T) {
	t.Parallel()
	requireJQ(t)
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not on PATH")
	}
	steps := ciTestJob(t)
	var run, timesRun string
	for _, s := range steps {
		switch s.Name {
		case "Test":
			run = s.Run
		case "Check test times":
			timesRun = s.Run
		}
	}
	if run == "" {
		t.Fatal("no step named Test")
	}

	const pkg = "example.com/m/a"
	passing := eventsJSON(append(passingTest(pkg, "TestOne"),
		out(pkg, "", "PASS\n"), out(pkg, "", "ok  \t"+pkg+"\t0.5s\n"))...)
	failing := eventsJSON(
		out(pkg, "TestBad", "=== RUN   TestBad\n"),
		out(pkg, "TestBad", "    x_test.go:9: boom\n"),
		out(pkg, "TestBad", "--- FAIL: TestBad (0.00s)\n"),
		testEvent{"fail", pkg, "TestBad", ""},
		out(pkg, "", "FAIL\t"+pkg+"\t0.1s\n"),
	)
	tests := []struct {
		name    string
		fixture string
		status  int
		code    int
		want    string
	}{
		{"pass", passing, 0, 0, "ok  \t" + pkg + "\t0.5s\n"},
		{"fail", failing, 1, 1, "=== RUN   TestBad\n    x_test.go:9: boom\n--- FAIL: TestBad (0.00s)\nFAIL\t" + pkg + "\t0.1s\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			runner := filepath.Join(dir, "runner")
			work := filepath.Join(dir, "work")
			for _, d := range []string{bin, runner, work} {
				if err := os.Mkdir(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(repoScripts(t), filepath.Join(work, "scripts")); err != nil {
				t.Fatal(err)
			}
			fixture := filepath.Join(dir, "fixture.json")
			if err := os.WriteFile(fixture, []byte(tt.fixture), 0o644); err != nil {
				t.Fatal(err)
			}
			fake := fmt.Sprintf("#!/bin/sh\ncat %q\nexit %d\n", fixture, tt.status)
			if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), bash, "-c", run)
			cmd.Dir = work
			cmd.Env = append(os.Environ(), "RUNNER_TEMP="+runner, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			code := 0
			if err := cmd.Run(); err != nil {
				var ee *exec.ExitError
				if !errors.As(err, &ee) {
					t.Fatal(err)
				}
				code = ee.ExitCode()
			}
			if code != tt.code || stdout.String() != tt.want {
				t.Fatalf("code %d, output %q, stderr %q, want code %d, output %q", code, stdout.String(), stderr.String(), tt.code, tt.want)
			}
			saved, err := os.ReadFile(filepath.Join(runner, "test.json"))
			if err != nil {
				t.Fatal(err)
			}
			if string(saved) != tt.fixture {
				t.Fatalf("test.json = %q, want the full fixture", saved)
			}
		})
	}
	if !strings.Contains(timesRun, `"$RUNNER_TEMP/test.json"`) || !strings.Contains(timesRun, "scripts/check-test-times.sh") {
		t.Errorf("Check test times step does not read $RUNNER_TEMP/test.json: %q", timesRun)
	}
}
