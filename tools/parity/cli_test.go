package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/testexec"
)

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func flagsByName(t *testing.T, flags []cliFlag, name string) cliFlag {
	t.Helper()
	for _, f := range flags {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("no flag %q in %+v", name, flags)
	return cliFlag{}
}

func TestParseHelp(t *testing.T) {
	t.Parallel()

	t.Run("root lists commands but not help", func(t *testing.T) {
		t.Parallel()
		doc, err := parseHelp(readTestdata(t, "help/root.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if got, want := strings.Join(doc.Subcommands, ","), "list,nested,version"; got != want {
			t.Errorf("subcommands = %q, want %q", got, want)
		}
		if !strings.HasPrefix(doc.Long, "fakecli is a small program") {
			t.Errorf("long = %q", doc.Long)
		}
		if got := flagsByName(t, doc.Flags, "config"); got.Scope != scopeLocal || got.Type != "string" {
			t.Errorf("config = %+v", got)
		}
	})

	t.Run("local and global flags", func(t *testing.T) {
		t.Parallel()
		doc, err := parseHelp(readTestdata(t, "help/list.txt"))
		if err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			name string
			want cliFlag
		}{
			{"watch", cliFlag{Name: "watch", Shorthand: "w", Type: "bool", Scope: scopeLocal, Description: "poll and show the list again whenever it changes"}},
			{"interval", cliFlag{Name: "interval", Type: "duration", Default: "1s", Scope: scopeLocal, Description: "how often to poll"}},
			{"name", cliFlag{Name: "name", Type: "string", Default: "ralph-next", Scope: scopeLocal, Description: "name to filter by"}},
			{"status", cliFlag{Name: "status", Type: "strings", Default: "[a,b]", Scope: scopeLocal, Description: "only these statuses"}},
			{"ratio", cliFlag{Name: "ratio", Type: "float", Default: "0.5", Scope: scopeLocal, Description: "ratio of rows"}},
			{"project-dir", cliFlag{Name: "project-dir", Type: "string", Scope: scopeGlobal, Description: "project directory (default: the working directory)"}},
		}
		for _, c := range cases {
			if got := flagsByName(t, doc.Flags, c.name); got != c.want {
				t.Errorf("flag %s = %+v, want %+v", c.name, got, c.want)
			}
		}
		if want := "List things in order.\n\nWith --watch the list is shown again whenever it changes.\n\nExit codes: 0 on success, 3 when a person is needed,\n1 on errors."; doc.Long != want {
			t.Errorf("long = %q, want %q", doc.Long, want)
		}
		if got, want := exitCodes(doc.Long), "Exit codes: 0 on success, 3 when a person is needed,\n1 on errors."; got != want {
			t.Errorf("exitCodes = %q, want %q", got, want)
		}
		if len(doc.Subcommands) != 0 {
			t.Errorf("subcommands = %v", doc.Subcommands)
		}
	})

	t.Run("arguments in the usage line", func(t *testing.T) {
		t.Parallel()
		doc, err := parseHelp(readTestdata(t, "help/show.txt"))
		if err != nil {
			t.Fatal(err)
		}
		got, err := usageArgs(doc.UsageLine, "nested show")
		if err != nil {
			t.Fatal(err)
		}
		if want := "<id> [name]"; got != want {
			t.Errorf("args = %q, want %q", got, want)
		}
		if f := flagsByName(t, doc.Flags, "all"); f.Default != "true" || f.Type != "bool" {
			t.Errorf("all = %+v", f)
		}
		if _, err := usageArgs(doc.UsageLine, "nested other"); err == nil {
			t.Error("a mismatched path is accepted")
		}
	})

	t.Run("empty defaults and wrapped descriptions", func(t *testing.T) {
		t.Parallel()
		doc, err := parseHelp(readTestdata(t, "help/empty-list.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if f := flagsByName(t, doc.Flags, "exclude"); f.Default != "" || f.Type != "strings" || f.Description != "paths to leave alone" {
			t.Errorf("exclude = %+v", f)
		}
		if f := flagsByName(t, doc.Flags, "label"); f.Default != "" || f.Description != "label to match" {
			t.Errorf("label = %+v", f)
		}
		want := "a very long description that wraps onto a second line and a third (default: 30 days)"
		if f := flagsByName(t, doc.Flags, "older-than"); f.Description != want || f.Default != "" {
			t.Errorf("older-than = %+v", f)
		}
		if f := flagsByName(t, doc.Flags, "quiet"); f.Default != "true" {
			t.Errorf("quiet = %+v", f)
		}
	})

	t.Run("a varname with spaces is the type", func(t *testing.T) {
		t.Parallel()
		doc, err := parseHelp("Usage:\n  ralph init [flags]\n\nFlags:\n      --ralph-command ralph mcp   command to run (default \"ralph\")\n")
		if err != nil {
			t.Fatal(err)
		}
		f := flagsByName(t, doc.Flags, "ralph-command")
		if f.Type != "ralph mcp" || f.Default != "ralph" || f.Description != "command to run" {
			t.Errorf("ralph-command = %+v", f)
		}
	})

	t.Run("errors", func(t *testing.T) {
		t.Parallel()
		if _, err := parseHelp("just some text\n"); err == nil {
			t.Error("text without Usage: parses")
		}
		if _, err := parseHelp("Usage:\n  x [flags]\n\nFlags:\n  garbage\n"); err == nil {
			t.Error("a bad flag line parses")
		}
	})
}

func buildFakeCLI(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds a program")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("no go tool: %v", err)
	}
	bin := filepath.Join(t.TempDir(), "fakecli")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.CommandContext(t.Context(), goBin, "build", "-o", bin, "./testdata/fakecli")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fakecli: %v\n%s", err, out)
	}
	return bin
}

func TestInventoryFakeCLI(t *testing.T) {
	t.Parallel()
	bin := buildFakeCLI(t)
	parent := []string{"PATH=" + os.Getenv("PATH"), "RALPH_PROJECT_DIR=/leak", "HOME=/leak"}

	t.Run("matches the expected inventory", func(t *testing.T) {
		t.Parallel()
		got, err := collectInventory(context.Background(), bin, parent)
		if err != nil {
			t.Fatal(err)
		}
		var want inventory
		if err := json.Unmarshal([]byte(readTestdata(t, "fakecli.json")), &want); err != nil {
			t.Fatal(err)
		}
		gotJSON, _ := json.MarshalIndent(got, "", "  ")
		wantJSON, _ := json.MarshalIndent(want, "", "  ")
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("inventory differs\ngot:\n%s\nwant:\n%s", gotJSON, wantJSON)
		}
		if want := "fakecli 1.0.0 env=clean"; got.BinaryVersion != want {
			t.Errorf("binary_version = %q, want %q (RALPH_ variables or the real HOME leaked)", got.BinaryVersion, want)
		}
	})

	t.Run("a failing help names the path", func(t *testing.T) {
		t.Parallel()
		broken := filepath.Join(filepath.Dir(bin), "fakecli-broken")
		data, err := os.ReadFile(bin)
		if err != nil {
			t.Fatal(err)
		}
		if err := testexec.WriteFile(broken, data, 0o755); err != nil {
			t.Fatal(err)
		}
		_, err = collectInventory(context.Background(), broken, parent)
		if err == nil {
			t.Fatal("no error")
		}
		if !strings.Contains(err.Error(), `"nested sub"`) || !strings.Contains(err.Error(), "boom") {
			t.Errorf("error = %v", err)
		}
	})

	t.Run("a missing binary is an error", func(t *testing.T) {
		t.Parallel()
		_, err := collectInventory(context.Background(), filepath.Join(t.TempDir(), "absent"), parent)
		if err == nil || !strings.Contains(err.Error(), "<root>") {
			t.Errorf("error = %v", err)
		}
	})
}

func TestMinimalEnv(t *testing.T) {
	t.Parallel()
	got := minimalEnv([]string{"A=1", "RALPH_X=2", "PATH=/bin", "HOME=/root"}, "/tmp/h")
	if want := "HOME=/tmp/h PATH=/bin"; strings.Join(got, " ") != want {
		t.Errorf("env = %v, want %q", got, want)
	}
}
