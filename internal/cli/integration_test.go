package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/harness/claudecode"
	"github.com/bengearig/ralph/internal/names"
)

const (
	earlierHarness = "test_earlier_templates"
	earlierReceive = "an earlier receive template\n"
)

var (
	registerEarlier sync.Once
	commandsDir     = filepath.Join(".claude", "commands", names.CommandNamespace)
	noticePrefix    = names.Binary + ": "
)

func useEarlierHarness() {
	registerEarlier.Do(func() {
		earlier := map[string][]string{"receive.md": {claudecode.CommandDigest([]byte(earlierReceive))}}
		harness.RegisterInstaller(earlierHarness, func(*config.Config) (harness.Installer, error) {
			return claudecode.NewWithEarlier(earlier), nil
		})
	})
}

// staleProject installs the integration, then regresses receive.md to an
// earlier template and selects the harness that recognizes it.
func staleProject(t *testing.T, update string) (Runtime, *bytes.Buffer, *bytes.Buffer, string) {
	t.Helper()
	useEarlierHarness()
	rt, out, errOut := testRuntime(t)
	initProject(t, rt)
	dir := rt.WorkDir
	cfg := "harness:\n  default: " + earlierHarness + "\ninit:\n  update: " + update + "\n"
	if err := os.WriteFile(config.ProjectPath(dir), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	receive := filepath.Join(dir, commandsDir, "receive.md")
	if err := os.WriteFile(receive, []byte(earlierReceive), 0o644); err != nil {
		t.Fatal(err)
	}
	return rt, out, errOut, receive
}

func runCmd(t *testing.T, rt Runtime, out, errOut *bytes.Buffer, args ...string) (string, string) {
	t.Helper()
	out.Reset()
	errOut.Reset()
	if err := Execute(context.Background(), rt, args); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return out.String(), errOut.String()
}

func noticeLines(stderr string) []string {
	var lines []string
	for _, l := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(l, noticePrefix) {
			lines = append(lines, l)
		}
	}
	return lines
}

func TestFreshnessAuto(t *testing.T) {
	t.Parallel()
	rt, out, errOut, receive := staleProject(t, "auto")
	want := noticePrefix + "updated 1 integration file(s) for this version"

	stdout, stderr := runCmd(t, rt, out, errOut, "initiative", "list")
	if got := noticeLines(stderr); len(got) != 1 || got[0] != want {
		t.Errorf("stderr = %q, want the line %q", stderr, want)
	}
	data, err := os.ReadFile(receive)
	if err != nil || string(data) == earlierReceive {
		t.Errorf("receive.md = %q, %v; want it updated", data, err)
	}

	stdout2, stderr2 := runCmd(t, rt, out, errOut, "initiative", "list")
	if stderr2 != "" {
		t.Errorf("second run stderr = %q, want empty", stderr2)
	}
	if stdout != stdout2 {
		t.Errorf("stdout = %q, want the command's own output %q", stdout, stdout2)
	}
}

func TestFreshnessManual(t *testing.T) {
	t.Parallel()
	rt, out, errOut, receive := staleProject(t, "manual")
	want := noticePrefix + `integration files are out of date; run "` + names.Binary + ` init"`

	_, stderr := runCmd(t, rt, out, errOut, "initiative", "list")
	if got := noticeLines(stderr); len(got) != 1 || got[0] != want {
		t.Errorf("stderr = %q, want the line %q", stderr, want)
	}
	if data, err := os.ReadFile(receive); err != nil || string(data) != earlierReceive {
		t.Errorf("receive.md = %q, %v; want it unchanged", data, err)
	}

	for _, mode := range []string{"manual", "auto"} {
		rt, out, errOut, _ := staleProject(t, mode)
		custom := filepath.Join(rt.WorkDir, commandsDir, "status.md")
		if err := os.WriteFile(custom, []byte("mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, stderr := runCmd(t, rt, out, errOut, "initiative", "list")
		wantCustom := noticePrefix + `1 integration file(s) are customized; run "` + names.Binary + ` init --force" to replace them, or list them in init.ignore`
		if !strings.Contains(stderr, wantCustom+"\n") {
			t.Errorf("%s: stderr = %q, want the line %q", mode, stderr, wantCustom)
		}
	}
}

func TestFreshnessSkippedCommands(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"init"}, {"version"}, {"config", "show"}, {"mcp", "--help"}} {
		rt, out, errOut, _ := staleProject(t, "manual")
		_, stderr := runCmd(t, rt, out, errOut, args...)
		if lines := noticeLines(stderr); len(lines) != 0 {
			t.Errorf("%v: notices = %q, want none", args, lines)
		}
	}

	rt, out, errOut := testRuntime(t)
	runCmd(t, rt, out, errOut, "init", "--no-harness")
	for _, args := range [][]string{{"initiative", "list"}, {"status"}, {"task", "list"}, {"doc", "list"}} {
		_, stderr := runCmd(t, rt, out, errOut, args...)
		if stderr != "" {
			t.Errorf("%v: stderr = %q, want empty without integration", args, stderr)
		}
	}
}

func TestFreshnessFailureIsWarning(t *testing.T) {
	t.Parallel()
	rt, out, errOut := testRuntime(t)
	initProject(t, rt)
	claudeMD := filepath.Join(rt.WorkDir, "CLAUDE.md")
	if err := os.Remove(claudeMD); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(claudeMD, 0o755); err != nil {
		t.Fatal(err)
	}
	_, stderr := runCmd(t, rt, out, errOut, "initiative", "list")
	if want := noticePrefix + "warning: could not check the integration files"; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want a line with %q", stderr, want)
	}
}

func TestMCPNotice(t *testing.T) {
	t.Parallel()
	rt, _, errOut, _ := staleProject(t, "manual")
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	var raw strings.Builder
	rt.In = inR
	rt.Out = outW
	done := make(chan error, 1)
	go func() {
		err := Execute(context.Background(), rt, []string{"mcp"})
		_ = outW.Close()
		done <- err
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).
		Connect(ctx, &mcp.IOTransport{Reader: io.NopCloser(io.TeeReader(outR, &raw)), Writer: inW}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := noticePrefix + `integration files are out of date; run "` + names.Binary + ` init"`
	if got := cs.InitializeResult().Instructions; !strings.Contains(got, want) {
		t.Errorf("instructions = %q, want %q", got, want)
	}
	if err := inW.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("mcp returned %v", err)
		}
	case <-ctx.Done():
		t.Fatal("mcp did not return")
	}
	_ = cs.Close()
	for _, line := range strings.Split(strings.TrimSpace(raw.String()), "\n") {
		if !strings.HasPrefix(line, "{") || !strings.Contains(line, `"jsonrpc":"2.0"`) {
			t.Errorf("standard output carried a non-protocol line: %q", line)
		}
	}
	if strings.Contains(errOut.String(), want) {
		t.Errorf("notice went to standard error: %q", errOut.String())
	}
}
