//go:build unix

package claudecode

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/testexec"
)

func TestLaunchArgvIsInteractiveWithPrompt(t *testing.T) {
	t.Parallel()
	h := New(config.ClaudeCodeConfig{Binary: "/opt/claude", PermissionMode: "auto", MaxBudgetUSD: 2, ExtraArgs: []string{"--print"}})
	got := h.LaunchCommand(harness.LaunchRequest{Prompt: "/ralph:receive I-5"})
	if want := []string{"/opt/claude", "/ralph:receive I-5"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("argv = %q, want %q", got, want)
	}
	for _, a := range got {
		if strings.HasPrefix(a, "--") {
			t.Errorf("argv has flag %q", a)
		}
	}
}

func TestLaunchMissingBinaryWrapsNotFound(t *testing.T) {
	t.Parallel()
	h := New(config.ClaudeCodeConfig{Binary: "ralph-no-such-claude-binary"})
	_, err := h.Launch(context.Background(), harness.LaunchRequest{Prompt: "x", WorkDir: t.TempDir()})
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("err = %v, want exec.ErrNotFound", err)
	}
}

func TestLaunchStreamsAreAttached(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\npwd >&2\nprintf '%s\\n' \"$1\"\ncat\nexit 7\n"
	if err := testexec.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	var out, errOut bytes.Buffer
	h := New(config.ClaudeCodeConfig{Binary: bin})
	code, err := h.Launch(context.Background(), harness.LaunchRequest{
		Prompt: "hello", WorkDir: work, Stdin: strings.NewReader("typed\n"), Stdout: &out, Stderr: &errOut,
	})
	if err != nil {
		t.Fatal(err)
	}
	if code != 7 {
		t.Errorf("exit code = %d, want 7", code)
	}
	if out.String() != "hello\ntyped\n" {
		t.Errorf("stdout = %q", out.String())
	}
	if got := strings.TrimSpace(errOut.String()); !strings.HasSuffix(got, filepath.Base(work)) {
		t.Errorf("stderr = %q, want the working directory", got)
	}
}
