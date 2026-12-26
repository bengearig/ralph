package claudecode

import (
	"os"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/workflow"
)

func TestInstallShippedEarlierRelease(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/receive-v0.2.0.md")
	if err != nil {
		t.Fatal(err)
	}
	old := strings.ReplaceAll(string(raw), "\r\n", "\n")
	want, err := workflow.RenderCommand("receive")
	if err != nil {
		t.Fatal(err)
	}
	if old == string(want) {
		t.Fatal("the fixture no longer differs from the current command")
	}
	receive := commandPath("receive")
	released := &Harness{earlier: shippedCommands}

	for name, content := range map[string]string{"lf": old, "crlf": strings.ReplaceAll(old, "\n", "\r\n")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			write(t, root, receive, content)
			c := byPath(install(t, released, root, harness.InstallOptions{}))[receive]
			if c.Action != harness.Updated || c.Note != "updated from an earlier ralph version" || read(t, root, receive) != string(want) {
				t.Errorf("change = %+v", c)
			}
		})
		t.Run(name+" edited", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			edited := content + "mine\n"
			write(t, root, receive, edited)
			c := byPath(install(t, released, root, harness.InstallOptions{}))[receive]
			if c.Action != harness.Skipped || read(t, root, receive) != edited {
				t.Errorf("change = %+v", c)
			}
		})
	}
}

func TestInstallShippedCurrentCRLF(t *testing.T) {
	t.Parallel()
	want, err := workflow.RenderCommand("status")
	if err != nil {
		t.Fatal(err)
	}
	crlf := strings.ReplaceAll(string(want), "\n", "\r\n")
	status := commandPath("status")
	released := &Harness{earlier: shippedCommands}

	for name, opts := range map[string]harness.InstallOptions{
		"dry run": {DryRun: true},
		"real":    {},
		"force":   {Force: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			write(t, root, status, crlf)
			c := byPath(install(t, released, root, opts))[status]
			if c.Action != harness.Unchanged || c.Note != "" {
				t.Errorf("change = %+v", c)
			}
			if read(t, root, status) != crlf {
				t.Error("file was rewritten")
			}
		})
	}
}
