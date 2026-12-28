package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/workflow"
)

func runInitCmd(t *testing.T, rt Runtime, out *bytes.Buffer, args ...string) []string {
	t.Helper()
	out.Reset()
	if err := Execute(context.Background(), rt, append([]string{"init"}, args...)); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(out.String()), "\n")[1:]
}

func listTree(t *testing.T, dir string) []string {
	t.Helper()
	var got []string
	err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err == nil {
			got = append(got, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestInitCreatesProject(t *testing.T) {
	t.Parallel()
	rt, out, errOut := testRuntime(t)
	rows := runInitCmd(t, rt, out, "--no-harness")
	if len(rows) != 4 {
		t.Fatalf("rows = %q, want four", rows)
	}
	for _, r := range rows {
		if !strings.HasSuffix(r, "created") {
			t.Errorf("row %q, want created", r)
		}
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr = %q, want empty", errOut.String())
	}

	cfgPath := filepath.Join(rt.WorkDir, names.ProjectDir, "config.yaml")
	body, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(body)), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			t.Errorf("config line %q is not a comment", l)
		}
	}
	if !strings.HasPrefix(string(body), "# "+names.Binary+" configuration; uncomment a line to change it.\n") {
		t.Errorf("config starts %q", body)
	}
	loaded, err := config.Load(config.Sources{ProjectFile: cfgPath})
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded.Config, defaults.Config) {
		t.Errorf("config = %+v, want the defaults %+v", loaded.Config, defaults.Config)
	}

	if _, err := os.Stat(filepath.Join(rt.WorkDir, names.ProjectDir, "ralph.db")); err != nil {
		t.Errorf("database: %v", err)
	}
	ignore, err := os.ReadFile(filepath.Join(rt.WorkDir, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(ignore), localIgnore); got != 1 {
		t.Errorf(".gitignore = %q, want the ignore line once", ignore)
	}
}

func TestInitIsIdempotent(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	gitignore := filepath.Join(rt.WorkDir, ".gitignore")
	if err := os.WriteFile(gitignore, []byte("/bin/\nnode_modules"), 0o644); err != nil {
		t.Fatal(err)
	}
	runInitCmd(t, rt, out, "--no-harness")

	cfgPath := filepath.Join(rt.WorkDir, names.ProjectDir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("loop:\n  stall_threshold: 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rows := runInitCmd(t, rt, out, "--no-harness")
	if len(rows) != 4 {
		t.Fatalf("rows = %q, want four", rows)
	}
	for _, r := range rows {
		if !strings.HasSuffix(r, "unchanged") {
			t.Errorf("row %q, want unchanged", r)
		}
	}
	if body, _ := os.ReadFile(cfgPath); string(body) != "loop:\n  stall_threshold: 5\n" {
		t.Errorf("config = %q, want it untouched", body)
	}
	ignore, _ := os.ReadFile(gitignore)
	if want := "/bin/\nnode_modules\n" + localIgnore; string(ignore) != want {
		t.Errorf(".gitignore = %q, want %q", ignore, want)
	}

}

func TestInitForceKeepsConfig(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	cfgRel := names.ProjectDir + "/config.yaml"
	cfgPath := config.ProjectPath(rt.WorkDir)
	cmdRel := ".claude/commands/" + names.CommandNamespace + "/receive.md"
	cmdPath := filepath.Join(rt.WorkDir, filepath.FromSlash(cmdRel))
	const (
		edited = "# mine\nloop:\n  stall_threshold: 5\n"
		kept   = "unchanged kept: --force replaces only integration files"
	)
	runInitCmd(t, rt, out)

	// The template needs no note.
	if got := initRows(t, rt, out, "--force")[cfgRel]; got != "unchanged" {
		t.Errorf("template config row = %q, want unchanged", got)
	}

	writeConfig := func() {
		t.Helper()
		for path, body := range map[string]string{cfgPath: edited, cmdPath: "mine\n"} {
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeConfig()
	for _, args := range [][]string{nil, {"--dry-run"}} {
		if got := initRows(t, rt, out, args...)[cfgRel]; strings.Contains(got, "kept") {
			t.Errorf("%v: config row = %q, want no note without --force", args, got)
		}
	}

	before := listTree(t, rt.WorkDir)
	rows := initRows(t, rt, out, "--force", "--dry-run")
	if rows[cfgRel] != "would be "+kept || rows[cmdRel] != "would be updated" {
		t.Errorf("dry run rows = %v", rows)
	}
	if after := listTree(t, rt.WorkDir); !reflect.DeepEqual(before, after) {
		t.Errorf("tree changed: %q -> %q", before, after)
	}
	for path, want := range map[string]string{cfgPath: edited, cmdPath: "mine\n"} {
		if body, err := os.ReadFile(path); err != nil || string(body) != want {
			t.Errorf("dry run: %s = %q, %v", path, body, err)
		}
	}

	rows = initRows(t, rt, out, "--force")
	if rows[cfgRel] != kept || rows[cmdRel] != "updated" {
		t.Errorf("forced rows = %v", rows)
	}
	if body, err := os.ReadFile(cfgPath); err != nil || string(body) != edited {
		t.Errorf("config = %q, %v, want it untouched", body, err)
	}
	if body, err := os.ReadFile(cmdPath); err != nil || string(body) == "mine\n" {
		t.Errorf("command = %q, %v, want it replaced", body, err)
	}

	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	if got := initRows(t, rt, out, "--force", "--dry-run")[cfgRel]; got != "would be created" {
		t.Errorf("dry run row for a missing config = %q, want 'would be created'", got)
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Errorf("dry run: err = %v, want no config", err)
	}
	if got := initRows(t, rt, out, "--force")[cfgRel]; got != "created" {
		t.Errorf("row for a missing config = %q, want created", got)
	}
	if body, err := os.ReadFile(cfgPath); err != nil || !bytes.Equal(body, config.Template()) {
		t.Errorf("config = %q, %v, want the template", body, err)
	}
}

func TestInitDryRun(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	before := listTree(t, rt.WorkDir)
	rows := runInitCmd(t, rt, out, "--no-harness", "--dry-run")
	if after := listTree(t, rt.WorkDir); !reflect.DeepEqual(before, after) {
		t.Errorf("tree changed: %q -> %q", before, after)
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %q, want four", rows)
	}
	for _, r := range rows {
		if !strings.Contains(r, "would be created") {
			t.Errorf("row %q, want 'would be created'", r)
		}
	}

	runInitCmd(t, rt, out, "--no-harness")
	for _, r := range runInitCmd(t, rt, out, "--no-harness", "--dry-run") {
		if !strings.Contains(r, "would be unchanged") {
			t.Errorf("row %q, want 'would be unchanged'", r)
		}
	}
}

func TestInitJSON(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	if err := Execute(context.Background(), rt, []string{"init", "--no-harness", "--json"}); err != nil {
		t.Fatal(err)
	}
	var rows []struct{ Path, Action string }
	dec := json.NewDecoder(bytes.NewReader(out.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rows); err != nil {
		t.Fatalf("output %q: %v", out.String(), err)
	}
	if dec.More() || len(rows) != 4 {
		t.Fatalf("rows = %v from %q, want one array of four", rows, out.String())
	}
	for _, r := range rows {
		if r.Path == "" || r.Action != "created" {
			t.Errorf("row = %+v", r)
		}
	}
}

func TestInitProjectDirFlag(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	target := filepath.Join(t.TempDir(), "sub")
	runInitCmd(t, rt, out, "--project-dir", target)
	if _, err := os.Stat(filepath.Join(target, names.ProjectDir, "ralph.db")); err != nil {
		t.Error(err)
	}
}

func integrationPaths() []string {
	paths := []string{".mcp.json", ".claude/settings.json", "CLAUDE.md"}
	for _, w := range workflow.List() {
		paths = append(paths, ".claude/commands/"+names.CommandNamespace+"/"+w.Name+".md")
	}
	return paths
}

func initRows(t *testing.T, rt Runtime, out *bytes.Buffer, args ...string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, r := range runInitCmd(t, rt, out, args...) {
		f := strings.Fields(r)
		got[f[0]] = strings.Join(f[1:], " ")
	}
	return got
}

func readMCPServer(t *testing.T, dir, name string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.MCPServers[name]
}

func TestInitInstallsIntegration(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	rows := initRows(t, rt, out)
	want := integrationPaths()
	if len(rows) != 4+len(want) {
		t.Fatalf("rows = %v, want the project rows and %d integration rows", rows, len(want))
	}
	for p, a := range rows {
		if a != "created" {
			t.Errorf("row %q = %q, want created", p, a)
		}
	}
	for _, p := range want {
		if _, ok := rows[p]; !ok {
			t.Errorf("no row for %s", p)
		}
	}
	srv := readMCPServer(t, rt.WorkDir, names.MCPServerName)
	if srv["command"] != names.Binary || !reflect.DeepEqual(srv["args"], []any{"mcp"}) {
		t.Errorf("server = %v, want command %s and args [mcp]", srv, names.Binary)
	}
}

func TestInitRalphCommand(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	runInitCmd(t, rt, out, "--ralph-command", "/opt/bin/ralph")
	if got := readMCPServer(t, rt.WorkDir, names.MCPServerName)["command"]; got != "/opt/bin/ralph" {
		t.Errorf("command = %v", got)
	}
}

func TestInitNoHarness(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	if rows := runInitCmd(t, rt, out, "--no-harness"); len(rows) != 4 {
		t.Errorf("rows = %q, want four", rows)
	}
	for _, p := range integrationPaths() {
		if _, err := os.Stat(filepath.Join(rt.WorkDir, filepath.FromSlash(p))); !os.IsNotExist(err) {
			t.Errorf("%s: err = %v, want not exist", p, err)
		}
	}
}

func TestInitIntegrationIdempotentAndForce(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	runInitCmd(t, rt, out)
	for p, a := range initRows(t, rt, out) {
		if a != "unchanged" {
			t.Errorf("second run: %s = %q, want unchanged", p, a)
		}
	}

	cmdRel := ".claude/commands/" + names.CommandNamespace + "/receive.md"
	cmdPath := filepath.Join(rt.WorkDir, filepath.FromSlash(cmdRel))
	if err := os.WriteFile(cmdPath, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rows := initRows(t, rt, out)
	if !strings.HasPrefix(rows[cmdRel], "skipped") || !strings.Contains(rows[cmdRel], "--force") {
		t.Errorf("edited command row = %q, want skipped with the note", rows[cmdRel])
	}
	if body, _ := os.ReadFile(cmdPath); string(body) != "mine\n" {
		t.Errorf("command = %q, want it untouched", body)
	}
	if rows = initRows(t, rt, out, "--force"); rows[cmdRel] != "updated" {
		t.Errorf("forced row = %q, want updated", rows[cmdRel])
	}
	if body, _ := os.ReadFile(cmdPath); string(body) == "mine\n" {
		t.Error("--force left the edited command")
	}

	other := t.TempDir()
	mcp := `{"mcpServers":{"` + names.MCPServerName + `":{"type":"http","url":"http://x"}}}` + "\n"
	if err := os.WriteFile(filepath.Join(other, ".mcp.json"), []byte(mcp), 0o644); err != nil {
		t.Fatal(err)
	}
	rows = initRows(t, rt, out, "--project-dir", other)
	if !strings.HasPrefix(rows[".mcp.json"], "skipped") {
		t.Errorf(".mcp.json row = %q, want skipped", rows[".mcp.json"])
	}
	if body, _ := os.ReadFile(filepath.Join(other, ".mcp.json")); string(body) != mcp {
		t.Errorf(".mcp.json = %q, want it untouched", body)
	}
}

func TestInitDryRunIntegration(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	before := listTree(t, rt.WorkDir)
	rows := initRows(t, rt, out, "--dry-run")
	if after := listTree(t, rt.WorkDir); !reflect.DeepEqual(before, after) {
		t.Errorf("tree changed: %q -> %q", before, after)
	}
	for _, p := range integrationPaths() {
		if rows[p] != "would be created" {
			t.Errorf("%s = %q, want 'would be created'", p, rows[p])
		}
	}

	runInitCmd(t, rt, out)
	cmdRel := ".claude/commands/" + names.CommandNamespace + "/receive.md"
	cmdPath := filepath.Join(rt.WorkDir, filepath.FromSlash(cmdRel))
	if err := os.WriteFile(cmdPath, []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before = listTree(t, rt.WorkDir)
	rows = initRows(t, rt, out, "--dry-run", "--force")
	if rows[cmdRel] != "would be updated" {
		t.Errorf("%s = %q, want 'would be updated'", cmdRel, rows[cmdRel])
	}
	if after := listTree(t, rt.WorkDir); !reflect.DeepEqual(before, after) {
		t.Errorf("tree changed: %q -> %q", before, after)
	}
	if body, _ := os.ReadFile(cmdPath); string(body) != "stale\n" {
		t.Errorf("command = %q, want it untouched", body)
	}
}

func TestInitIgnore(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	cmdRel := ".claude/commands/" + names.CommandNamespace + "/receive.md"
	cfg := "init:\n  ignore:\n    - " + cmdRel + "\n    - CLAUDE.md\n"
	if err := os.MkdirAll(filepath.Join(rt.WorkDir, names.ProjectDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ProjectPath(rt.WorkDir), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	rows := initRows(t, rt, out)
	for _, p := range []string{cmdRel, "CLAUDE.md"} {
		if rows[p] != "unchanged ignored by init.ignore" {
			t.Errorf("%s = %q, want unchanged with the ignore note", p, rows[p])
		}
		if _, err := os.Stat(filepath.Join(rt.WorkDir, filepath.FromSlash(p))); !os.IsNotExist(err) {
			t.Errorf("%s: err = %v, want not exist", p, err)
		}
	}
	for _, p := range integrationPaths() {
		if p == cmdRel || p == "CLAUDE.md" {
			continue
		}
		if rows[p] != "created" {
			t.Errorf("%s = %q, want created", p, rows[p])
		}
	}
}

func TestInitIgnoreProjectFiles(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	if err := os.MkdirAll(filepath.Join(rt.WorkDir, names.ProjectDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ProjectPath(rt.WorkDir), []byte("init:\n  ignore: [.gitignore, "+names.ProjectDir+"/config.yaml]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rows := initRows(t, rt, out, "--no-harness", "--force")
	for _, p := range []string{".gitignore", names.ProjectDir + "/config.yaml"} {
		if rows[p] != "unchanged ignored by init.ignore" {
			t.Errorf("%s = %q, want unchanged with the ignore note", p, rows[p])
		}
	}
	if _, err := os.Stat(filepath.Join(rt.WorkDir, ".gitignore")); !os.IsNotExist(err) {
		t.Errorf(".gitignore: err = %v, want not exist", err)
	}
	if body, _ := os.ReadFile(config.ProjectPath(rt.WorkDir)); strings.HasPrefix(string(body), "# ") {
		t.Errorf("config was rewritten: %q", body)
	}
}

func TestInitUnknownHarness(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	if err := os.MkdirAll(filepath.Join(rt.WorkDir, names.ProjectDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ProjectPath(rt.WorkDir), []byte("harness:\n  default: nope\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err := Execute(context.Background(), rt, []string{"init"})
	if err == nil || !strings.Contains(err.Error(), "nope") || !strings.Contains(err.Error(), "claude_code") {
		t.Fatalf("err = %v, want it to name nope and list claude_code", err)
	}
	for _, p := range integrationPaths() {
		if _, err := os.Stat(filepath.Join(rt.WorkDir, filepath.FromSlash(p))); !os.IsNotExist(err) {
			t.Errorf("%s: err = %v, want not exist", p, err)
		}
	}
}

func TestInitJSONIncludesIntegration(t *testing.T) {
	t.Parallel()
	rt, out, _ := testRuntime(t)
	if err := Execute(context.Background(), rt, []string{"init", "--json"}); err != nil {
		t.Fatal(err)
	}
	var rows []struct{ Path, Action, Note string }
	dec := json.NewDecoder(bytes.NewReader(out.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rows); err != nil {
		t.Fatalf("output %q: %v", out.String(), err)
	}
	if dec.More() {
		t.Fatalf("output %q has more than one value", out.String())
	}
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.Path] = true
		if r.Action != "created" {
			t.Errorf("row = %+v", r)
		}
	}
	for _, p := range integrationPaths() {
		if !seen[p] {
			t.Errorf("no JSON row for %s", p)
		}
	}
}
