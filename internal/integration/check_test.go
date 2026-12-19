package integration

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
	_ "github.com/bengearig/ralph/internal/harness/claudecode" // registers the claude_code installer
	"github.com/bengearig/ralph/internal/names"
)

func testConfig(t *testing.T, ignore ...string) *config.Config {
	t.Helper()
	l, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatal(err)
	}
	l.Config.Init.Ignore = ignore
	return l.Config
}

func install(t *testing.T, root string, cfg *config.Config) {
	t.Helper()
	inst, err := harness.NewInstaller(cfg.Harness.Default, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inst.Install(root, harness.InstallOptions{}); err != nil {
		t.Fatal(err)
	}
}

func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			got[p] = "<dir>"
			return nil
		}
		data, err := os.ReadFile(p)
		got[p] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func paths(cs []harness.Change) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Path)
	}
	slices.Sort(out)
	return out
}

func TestCheckNotInstalled(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	poc := t.TempDir()
	write(t, poc, ".mcp.json", `{"mcpServers":{"ralph":{"type":"stdio","command":"ralph","args":["mcp"]}}}`)
	write(t, poc, ".claude/commands/ralph/receive.md", "poc")
	write(t, poc, "CLAUDE.md", "<!-- ralph:begin -->\npoc\n<!-- ralph:end -->\n")
	for name, root := range map[string]string{"empty": t.TempDir(), "poc": poc} {
		before := snapshot(t, root)
		res, err := Check(context.Background(), root, cfg)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.Installed || res.Stale != nil || res.Customized != nil {
			t.Errorf("%s: result = %+v, want not installed", name, res)
		}
		if after := snapshot(t, root); !reflect.DeepEqual(before, after) {
			t.Errorf("%s: Check changed the project", name)
		}
	}
}

func TestCheckUpToDate(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	root := t.TempDir()
	install(t, root, cfg)
	before := snapshot(t, root)
	res, err := Check(context.Background(), root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Installed || len(res.Stale) != 0 || len(res.Customized) != 0 {
		t.Errorf("result = %+v, want installed and current", res)
	}
	if after := snapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Error("Check wrote to the project")
	}
}

func TestCheckStaleAndCustomized(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t, ".claude/commands/"+names.CommandNamespace+"/status.md")
	root := t.TempDir()
	install(t, root, cfg)
	cmds := ".claude/commands/" + names.CommandNamespace + "/"
	for _, rel := range []string{cmds + "import.md", cmds + "search.md", cmds + "status.md"} {
		if err := os.Remove(filepath.Join(root, rel)); err != nil {
			t.Fatal(err)
		}
	}
	write(t, root, cmds+"receive.md", "my own receive\n")
	write(t, root, "CLAUDE.md", names.ClaudeMDBegin+"\nold section\n"+names.ClaudeMDEnd+"\n")
	write(t, root, ".mcp.json", `{"mcpServers":{"`+names.MCPServerName+`":{"type":"stdio","command":"/opt/bin/other","args":["mcp"]}}}`)

	res, err := Check(context.Background(), root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{cmds + "import.md", cmds + "search.md", "CLAUDE.md"}; !reflect.DeepEqual(paths(res.Stale), want) {
		t.Errorf("stale = %v, want %v", paths(res.Stale), want)
	}
	if want := []string{cmds + "receive.md"}; !reflect.DeepEqual(paths(res.Customized), want) {
		t.Errorf("customized = %v, want %v", paths(res.Customized), want)
	}
	for _, c := range res.Customized {
		if c.Action != harness.Skipped {
			t.Errorf("customized change = %+v", c)
		}
	}
}

func TestCheckNeverOpensDatabase(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	root := t.TempDir()
	install(t, root, cfg)
	write(t, root, "CLAUDE.md", names.ClaudeMDBegin+"\nold\n"+names.ClaudeMDEnd+"\n")
	db := config.StoragePath(root, cfg)
	gone := func(when string) {
		t.Helper()
		if _, err := os.Stat(db); !os.IsNotExist(err) {
			t.Errorf("%s: database stat = %v, want not exist", when, err)
		}
		if _, err := os.Stat(filepath.Dir(db)); !os.IsNotExist(err) {
			t.Errorf("%s: state directory exists", when)
		}
	}
	gone("before")
	if _, err := Check(context.Background(), root, cfg); err != nil {
		t.Fatal(err)
	}
	gone("after Check")
	if _, err := Update(context.Background(), root, cfg); err != nil {
		t.Fatal(err)
	}
	gone("after Update")
}

func TestUpdate(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	root := t.TempDir()
	install(t, root, cfg)
	cmds := ".claude/commands/" + names.CommandNamespace + "/"
	if err := os.Remove(filepath.Join(root, cmds+"search.md")); err != nil {
		t.Fatal(err)
	}
	write(t, root, cmds+"receive.md", "my own receive\n")

	changes, err := Update(context.Background(), root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].Path != cmds+"search.md" || changes[0].Action != harness.Created {
		t.Errorf("changes = %+v, want search.md created", changes)
	}
	if _, err := os.Stat(filepath.Join(root, cmds+"search.md")); err != nil {
		t.Error(err)
	}
	got, err := os.ReadFile(filepath.Join(root, cmds+"receive.md"))
	if err != nil || string(got) != "my own receive\n" {
		t.Errorf("customized file = %q, %v; want it untouched", got, err)
	}
	res, err := Check(context.Background(), root, cfg)
	if err != nil || len(res.Stale) != 0 || len(res.Customized) != 1 {
		t.Errorf("after update: %+v, %v", res, err)
	}
}

func TestCheckReportsMissingReconcileCommand(t *testing.T) {
	t.Parallel()
	cfg := testConfig(t)
	root := t.TempDir()
	install(t, root, cfg)
	rel := ".claude/commands/" + names.CommandNamespace + "/reconcile.md"
	if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
		t.Fatalf("reconcile.md not installed: %v", err)
	}
	if err := os.Remove(filepath.Join(root, rel)); err != nil {
		t.Fatal(err)
	}
	res, err := Check(context.Background(), root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{rel}; !reflect.DeepEqual(paths(res.Stale), want) {
		t.Errorf("stale = %v, want %v", paths(res.Stale), want)
	}
}
