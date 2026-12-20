package ci

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
	_ "github.com/bengearig/ralph/internal/harness/claudecode" // registers the claude_code installer
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/workflow"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestRepositoryIntegrationCurrent(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	loaded, err := config.Load(config.Sources{})
	if err != nil {
		t.Skipf("the installer cannot be configured without a database: %v", err)
	}
	inst, err := harness.NewInstaller(loaded.Config.Harness.Default, loaded.Config)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := inst.Install(root, harness.InstallOptions{DryRun: true})
	if err != nil {
		t.Fatalf("installer dry run: %v", err)
	}
	var pending []string
	for _, c := range changes {
		if c.Action != harness.Unchanged {
			pending = append(pending, c.Path+": "+c.Action+" "+c.Note)
		}
	}
	if len(pending) > 0 {
		t.Errorf("integration files are not current; run ralph init --force and copy the result:\n%s", strings.Join(pending, "\n"))
	}
}

func TestRepositoryIntegrationContent(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)

	var mcp struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	readJSON(t, filepath.Join(root, ".mcp.json"), &mcp)
	server, ok := mcp.MCPServers[names.MCPServerName]
	switch {
	case !ok:
		t.Errorf(".mcp.json has no server %q", names.MCPServerName)
	case server.Command != names.Binary:
		t.Errorf(".mcp.json command = %q, want %q", server.Command, names.Binary)
	case !slices.Equal(server.Args, []string{"mcp"}):
		t.Errorf(".mcp.json args = %v, want [mcp]", server.Args)
	}

	var settings struct {
		Permissions struct {
			Allow []string `json:"allow"`
		} `json:"permissions"`
	}
	readJSON(t, filepath.Join(root, ".claude", "settings.json"), &settings)
	if rule := "mcp__" + names.MCPServerName; !slices.Contains(settings.Permissions.Allow, rule) {
		t.Errorf(".claude/settings.json allow = %v, want %q", settings.Permissions.Allow, rule)
	}

	for _, w := range workflow.List() {
		p := filepath.Join(root, ".claude", "commands", names.CommandNamespace, w.Name+".md")
		if _, err := os.Stat(p); err != nil {
			t.Errorf("no command file for workflow %q: %v", w.Name, err)
		}
	}

	data, err := os.ReadFile(filepath.Join(root, "CLAUDE.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if n := strings.Count(text, names.ClaudeMDBegin); n != 1 {
		t.Errorf("CLAUDE.md has %d begin markers, want 1", n)
	}
	if n := strings.Count(text, names.ClaudeMDEnd); n != 1 {
		t.Errorf("CLAUDE.md has %d end markers, want 1", n)
	}
	if strings.Index(text, names.ClaudeMDBegin) > strings.Index(text, names.ClaudeMDEnd) {
		t.Error("CLAUDE.md end marker precedes the begin marker")
	}
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}
