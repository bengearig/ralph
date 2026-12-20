package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const fakeInit = `
test -d .git || { echo "not a git repository" >&2; exit 1; }
mkdir -p .ralph-next .claude/commands/ralph-next
printf 'db' > .ralph-next/ralph.db
printf 'x: 1\n' > .ralph-next/config.yaml
printf '.ralph-next/ralph.db\n' > .gitignore
printf '{"mcpServers":{"ralph-next":{"command":"ralph-next","args":["mcp"],"type":"stdio"}}}' > .mcp.json
printf '{"permissions":{"allow":["mcp__ralph-next"]}}' > .claude/settings.json
printf '<!-- ralph-next:begin -->\nUse /ralph-next:receive.\n<!-- ralph-next:end -->\n' > CLAUDE.md
printf 'a' > .claude/commands/ralph-next/receive.md
printf 'b' > .claude/commands/ralph-next/status.md
`

func fakeBinary(t *testing.T, jsonFlag bool) string {
	t.Helper()
	body := "case \"$1\" in\nversion) echo 'fake 1.2'; exit 0;;\nesac\n"
	if jsonFlag {
		body += "if [ \"$2\" = \"--help\" ]; then echo '      --json   write JSON'; exit 0; fi\n" +
			"if [ \"$2\" != \"--json\" ]; then echo 'init needs --json' >&2; exit 1; fi\n"
	} else {
		body += "if [ \"$2\" != \"\" ]; then exit 0; fi\n"
	}
	return writeScript(t, "fakebinary", body+fakeInit)
}

func TestInstallInventory(t *testing.T) {
	t.Parallel()
	for name, jsonFlag := range map[string]bool{"with --json": true, "without --json": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inv, err := collectInstall(t.Context(), fakeBinary(t, jsonFlag), hostEnv())
			if err != nil {
				t.Fatal(err)
			}
			want := installInventory{
				BinaryVersion: "fake 1.2",
				Paths: []string{
					".claude/commands/ralph-next/receive.md", ".claude/commands/ralph-next/status.md", ".claude/settings.json",
					".gitignore", ".mcp.json", ".ralph-next/config.yaml", ".ralph-next/ralph.db", "CLAUDE.md",
				},
				Workflows:   []string{"ralph-next/receive.md", "ralph-next/status.md"},
				Servers:     []installServer{{Name: "ralph-next", Command: "ralph-next", Args: []string{"mcp"}}},
				Permissions: []string{"mcp__ralph-next"},
				Markers:     []string{"<!-- ralph-next:begin -->", "<!-- ralph-next:end -->"},
			}
			if !reflect.DeepEqual(inv, want) {
				t.Errorf("inventory =\n%+v\nwant\n%+v", inv, want)
			}
		})
	}
}

func TestInstallInventoryInitFailure(t *testing.T) {
	t.Parallel()
	failing := writeScript(t, "failing", "echo 'cannot init' >&2\nexit 3\n")
	if _, err := collectInstall(t.Context(), failing, hostEnv()); err == nil || !strings.Contains(err.Error(), "cannot init") {
		t.Errorf("err = %v", err)
	}
}

func TestInstallCommand(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "install.json")
	var stderr bytes.Buffer
	if code := run(t.Context(), []string{"install", "--binary", fakeBinary(t, true), "--out", out}, nil, &stderr, hostEnv()); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	inv, err := readInstall(out)
	if err != nil || len(inv.Paths) != 8 {
		t.Errorf("inventory = %+v, %v", inv, err)
	}
	if code := run(t.Context(), []string{"install", "--binary", "x"}, nil, &stderr, nil); code != 2 {
		t.Errorf("missing --out exit %d", code)
	}
	if _, err := readInstall(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Error("a missing file is accepted")
	}
}

func TestChangedPaths(t *testing.T) {
	t.Parallel()
	before := map[string]string{"a": "1", "b": "1", "gone": "1"}
	after := map[string]string{"a": "1", "b": "2", "c": "1"}
	if got, want := changedPaths(before, after), []string{"b", "c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("changedPaths = %v, want %v", got, want)
	}
}

func TestSnapshotSkipsGit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, f := range []string{".git/HEAD", "sub/a.txt"} {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := snapshotDir(dir)
	if err != nil || len(snap) != 1 || snap["sub/a.txt"] == "" {
		t.Errorf("snapshot = %v, %v", snap, err)
	}
}
