package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/workflow"
)

func install(t *testing.T, h *Harness, root string, opts harness.InstallOptions) []harness.Change {
	t.Helper()
	changes, err := h.Install(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	return changes
}

func newHarness() *Harness { return &Harness{earlier: map[string][]string{}} }

func write(t *testing.T, root, rel, body string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func read(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func readJSON(t *testing.T, root, rel string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(read(t, root, rel)), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func byPath(changes []harness.Change) map[string]harness.Change {
	m := map[string]harness.Change{}
	for _, c := range changes {
		m[c.Path] = c
	}
	return m
}

func commandPath(name string) string {
	return ".claude/commands/" + names.CommandNamespace + "/" + name + ".md"
}

func TestInstallFreshProject(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	changes := install(t, newHarness(), root, harness.InstallOptions{})

	want := []string{".mcp.json", ".claude/settings.json", "CLAUDE.md"}
	for _, w := range workflow.List() {
		want = append(want, commandPath(w.Name))
	}
	if len(changes) != len(want) {
		t.Fatalf("changes = %+v, want paths %v", changes, want)
	}
	for i, c := range changes {
		if c.Path != want[i] || c.Action != harness.Created || c.Note != "" {
			t.Errorf("change %d = %+v, want created %s", i, c, want[i])
		}
	}

	if _, err := os.Stat(filepath.Join(root, commandPath("reconcile"))); err != nil {
		t.Errorf("reconcile command not installed: %v", err)
	}

	entry := readJSON(t, root, ".mcp.json")["mcpServers"].(map[string]any)["ralph"].(map[string]any)
	if entry["type"] != "stdio" || entry["command"] != "ralph" || len(entry["args"].([]any)) != 1 || entry["args"].([]any)[0] != "mcp" {
		t.Errorf("mcp entry = %v", entry)
	}
	allow := readJSON(t, root, ".claude/settings.json")["permissions"].(map[string]any)["allow"].([]any)
	if len(allow) != 1 || allow[0] != "mcp__ralph" {
		t.Errorf("allow = %v", allow)
	}
	md := read(t, root, "CLAUDE.md")
	if !strings.Contains(md, names.ClaudeMDBegin) || !strings.Contains(md, names.ClaudeMDEnd) {
		t.Errorf("CLAUDE.md = %q", md)
	}
	if !strings.HasSuffix(read(t, root, ".mcp.json"), "}\n") || !strings.Contains(read(t, root, ".mcp.json"), "\n  \"mcpServers\"") {
		t.Errorf(".mcp.json formatting: %q", read(t, root, ".mcp.json"))
	}
	if st, err := os.Stat(filepath.Join(root, ".mcp.json")); err != nil || st.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, %v", st, err)
	}
}

func TestInstallIsIdempotent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	h := newHarness()
	first := install(t, h, root, harness.InstallOptions{})
	old := time.Now().Add(-time.Hour)
	for _, c := range first {
		if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(c.Path)), old, old); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range install(t, h, root, harness.InstallOptions{}) {
		if c.Action != harness.Unchanged || c.Note != "" {
			t.Errorf("second run: %+v", c)
		}
		st, err := os.Stat(filepath.Join(root, filepath.FromSlash(c.Path)))
		if err != nil || !st.ModTime().Equal(old) {
			t.Errorf("%s was rewritten: %v, %v", c.Path, st, err)
		}
	}
}

func TestInstallPreservesExistingContent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write(t, root, ".mcp.json", `{"mcpServers": {"other": {"type": "http", "url": "x"}}, "extra": 1}`)
	write(t, root, ".claude/settings.json", `{"model": "m", "permissions": {"allow": ["Bash(ls)"], "deny": ["Bash(rm)"]}}`)
	prior := "# Project\n\nprior text\n"
	write(t, root, "CLAUDE.md", prior)
	other := "other command\n"
	write(t, root, ".claude/commands/other/status.md", other)

	install(t, newHarness(), root, harness.InstallOptions{})

	m := readJSON(t, root, ".mcp.json")
	servers := m["mcpServers"].(map[string]any)
	if servers["other"] == nil || servers["ralph"] == nil || m["extra"] != float64(1) {
		t.Errorf(".mcp.json = %v", m)
	}
	s := readJSON(t, root, ".claude/settings.json")
	perms := s["permissions"].(map[string]any)
	allow := perms["allow"].([]any)
	if s["model"] != "m" || perms["deny"] == nil || len(allow) != 2 || allow[0] != "Bash(ls)" || allow[1] != "mcp__ralph" {
		t.Errorf("settings = %v", s)
	}
	if got, want := read(t, root, "CLAUDE.md"), prior+"\n"+ClaudeMDSection(); got != want {
		t.Errorf("CLAUDE.md = %q, want %q", got, want)
	}
	if got := read(t, root, ".claude/commands/other/status.md"); got != other {
		t.Errorf("other command changed: %q", got)
	}
}

func TestInstallMCPEntry(t *testing.T) {
	t.Parallel()
	differing := `{"mcpServers": {"ralph": {"type": "stdio", "command": "custom", "args": ["mcp"]}}}`
	other := `{"mcpServers": {"ralph": {"type": "http", "url": "x"}}}`
	entry := func(t *testing.T, root string) map[string]any {
		t.Helper()
		return readJSON(t, root, ".mcp.json")["mcpServers"].(map[string]any)["ralph"].(map[string]any)
	}

	t.Run("different entry skipped then forced", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		write(t, root, ".mcp.json", other)
		c := byPath(install(t, newHarness(), root, harness.InstallOptions{}))[".mcp.json"]
		if c.Action != harness.Skipped || c.Note != "a different ralph server entry exists; use --force to replace it" {
			t.Errorf("change = %+v", c)
		}
		if read(t, root, ".mcp.json") != other {
			t.Error("skipped file was modified")
		}
		c = byPath(install(t, newHarness(), root, harness.InstallOptions{Force: true}))[".mcp.json"]
		if c.Action != harness.Updated || entry(t, root)["command"] != "ralph" {
			t.Errorf("forced: %+v, %v", c, entry(t, root))
		}
	})
	t.Run("keep command", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		write(t, root, ".mcp.json", differing)
		c := byPath(install(t, newHarness(), root, harness.InstallOptions{KeepMCPCommand: true}))[".mcp.json"]
		if c.Action != harness.Unchanged || entry(t, root)["command"] != "custom" {
			t.Errorf("change = %+v, entry = %v", c, entry(t, root))
		}
		write(t, root, ".mcp.json", other)
		c = byPath(install(t, newHarness(), root, harness.InstallOptions{KeepMCPCommand: true}))[".mcp.json"]
		if c.Action != harness.Skipped {
			t.Errorf("non-stdio entry with keep: %+v", c)
		}
	})
	t.Run("ralph command", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		install(t, newHarness(), root, harness.InstallOptions{RalphCommand: "/opt/bin/ralph"})
		if got := entry(t, root)["command"]; got != "/opt/bin/ralph" {
			t.Errorf("command = %v", got)
		}
	})
	t.Run("invalid file", func(t *testing.T) {
		t.Parallel()
		for _, body := range []string{"{not json", "[1]", "null"} {
			root := t.TempDir()
			write(t, root, ".mcp.json", body)
			_, err := newHarness().Install(root, harness.InstallOptions{})
			if err == nil || !strings.Contains(err.Error(), ".mcp.json") {
				t.Errorf("%q: err = %v", body, err)
			}
			if read(t, root, ".mcp.json") != body {
				t.Errorf("%q: file was modified", body)
			}
		}
	})
	t.Run("settings wrong types", func(t *testing.T) {
		t.Parallel()
		for _, body := range []string{`{"permissions": []}`, `{"permissions": {"allow": "x"}}`} {
			root := t.TempDir()
			write(t, root, ".claude/settings.json", body)
			_, err := newHarness().Install(root, harness.InstallOptions{})
			if err == nil || !strings.Contains(err.Error(), ".claude/settings.json") {
				t.Errorf("%q: err = %v", body, err)
			}
		}
	})
}

func TestInstallCommandFiles(t *testing.T) {
	t.Parallel()
	status := commandPath("status")
	want, err := workflow.RenderCommand("status")
	if err != nil {
		t.Fatal(err)
	}
	run := func(h *Harness, root string, opts harness.InstallOptions) harness.Change {
		return byPath(install(t, h, root, opts))[status]
	}

	t.Run("edited", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		write(t, root, status, "mine\n")
		c := run(newHarness(), root, harness.InstallOptions{})
		if c.Action != harness.Skipped || c.Note != "locally modified; use --force to overwrite" || read(t, root, status) != "mine\n" {
			t.Errorf("skip: %+v", c)
		}
		c = run(newHarness(), root, harness.InstallOptions{Force: true})
		if c.Action != harness.Updated || c.Note != "" || read(t, root, status) != string(want) {
			t.Errorf("force: %+v", c)
		}
	})
	t.Run("earlier version", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		old := "old version\n"
		write(t, root, status, old)
		h := &Harness{earlier: map[string][]string{"status.md": {commandDigest([]byte(old))}}}
		c := run(h, root, harness.InstallOptions{})
		if c.Action != harness.Updated || c.Note != "updated from an earlier ralph version" || read(t, root, status) != string(want) {
			t.Errorf("earlier: %+v", c)
		}
	})
	t.Run("missing", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		install(t, newHarness(), root, harness.InstallOptions{})
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(status))); err != nil {
			t.Fatal(err)
		}
		if c := run(newHarness(), root, harness.InstallOptions{}); c.Action != harness.Created {
			t.Errorf("missing: %+v", c)
		}
	})
	t.Run("ignored", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		write(t, root, status, "stale\n")
		c := run(newHarness(), root, harness.InstallOptions{Ignore: []string{status}, Force: true})
		if c.Action != harness.Unchanged || c.Note != "ignored by init.ignore" || read(t, root, status) != "stale\n" {
			t.Errorf("ignored: %+v", c)
		}
	})
}

func TestInstallClaudeMD(t *testing.T) {
	t.Parallel()
	section := ClaudeMDSection()

	t.Run("replace in place", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		before, after := "before\n\n", "\nafter\n"
		write(t, root, "CLAUDE.md", before+names.ClaudeMDBegin+"\nstale\n"+names.ClaudeMDEnd+"\n"+after)
		c := byPath(install(t, newHarness(), root, harness.InstallOptions{}))["CLAUDE.md"]
		if c.Action != harness.Updated || read(t, root, "CLAUDE.md") != before+section+after {
			t.Errorf("change = %+v, file = %q", c, read(t, root, "CLAUDE.md"))
		}
	})
	t.Run("unbalanced", func(t *testing.T) {
		t.Parallel()
		for _, body := range []string{names.ClaudeMDBegin + "\n", names.ClaudeMDEnd + "\n" + names.ClaudeMDBegin + "\n"} {
			root := t.TempDir()
			write(t, root, "CLAUDE.md", body)
			_, err := newHarness().Install(root, harness.InstallOptions{})
			if err == nil || !strings.Contains(err.Error(), "CLAUDE.md") {
				t.Errorf("err = %v", err)
			}
			if read(t, root, "CLAUDE.md") != body {
				t.Error("file was modified")
			}
		}
	})
	t.Run("no trailing newline", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		write(t, root, "CLAUDE.md", "text")
		install(t, newHarness(), root, harness.InstallOptions{})
		if got := read(t, root, "CLAUDE.md"); got != "text\n\n"+section {
			t.Errorf("CLAUDE.md = %q", got)
		}
	})
}

func TestInstallDryRun(t *testing.T) {
	t.Parallel()
	h := newHarness()

	fresh := t.TempDir()
	dry := install(t, h, fresh, harness.InstallOptions{DryRun: true})
	entries, err := os.ReadDir(fresh)
	if err != nil || len(entries) != 0 {
		t.Errorf("dry run on fresh project wrote %v, %v", entries, err)
	}
	applied := install(t, h, t.TempDir(), harness.InstallOptions{})
	if !equalChanges(dry, applied) {
		t.Errorf("dry = %+v, applied = %+v", dry, applied)
	}

	root := t.TempDir()
	install(t, h, root, harness.InstallOptions{})
	status := commandPath("status")
	write(t, root, status, "stale\n")
	h2 := &Harness{earlier: map[string][]string{"status.md": {commandDigest([]byte("stale\n"))}}}
	dry = install(t, h2, root, harness.InstallOptions{DryRun: true})
	if read(t, root, status) != "stale\n" {
		t.Error("dry run rewrote the stale file")
	}
	applied = install(t, h2, root, harness.InstallOptions{})
	if !equalChanges(dry, applied) || byPath(applied)[status].Action != harness.Updated {
		t.Errorf("dry = %+v, applied = %+v", dry, applied)
	}
}

func equalChanges(a, b []harness.Change) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestClaudeMDSectionUsesNames(t *testing.T) {
	t.Parallel()
	s := ClaudeMDSection()
	for _, want := range []string{names.ToolName(""), "/" + names.CommandNamespace + ":receive", "/" + names.CommandNamespace + ":import", "/" + names.CommandNamespace + ":reconcile", "`" + names.Binary + " loop"} {
		if !strings.Contains(s, want) {
			t.Errorf("section lacks %q", want)
		}
	}
	for _, m := range []string{names.ClaudeMDBegin, names.ClaudeMDEnd} {
		if strings.Count(s, m) != 1 {
			t.Errorf("marker %q appears %d times", m, strings.Count(s, m))
		}
	}
	if strings.Contains(s, "{{") {
		t.Errorf("section has leftovers: %q", s)
	}
}

func TestClaudeMDSectionSaysWhatToDoAfterALoop(t *testing.T) {
	t.Parallel()
	flat := strings.Join(strings.Fields(ClaudeMDSection()), " ")
	want := "After running or checking a loop, present its suggestions (`SUGGESTION` notes) and the reasons of any `BLOCKED` tasks " +
		"to the person, and agree with them what to do. Do not turn a suggestion into work without their agreement."
	if !strings.Contains(flat, want) {
		t.Errorf("section lacks %q:\n%s", want, flat)
	}
}

func TestCommand(t *testing.T) {
	t.Parallel()
	h := New(config.ClaudeCodeConfig{Binary: "/usr/bin/claude", Model: "sonnet", PermissionMode: "auto", MaxBudgetUSD: 0.5, ExtraArgs: []string{"--max-turns", "40"}})
	got := strings.Join(h.Command(harness.Request{}), " ")
	want := "/usr/bin/claude --print --output-format stream-json --verbose --permission-prompts none --model sonnet --permission-mode auto --max-budget-usd 0.5 --max-turns 40"
	if got != want {
		t.Errorf("argv = %q", got)
	}
	got = strings.Join(h.Command(harness.Request{Model: "opus"}), " ")
	if !strings.Contains(got, "--model opus") || strings.Contains(got, "sonnet") {
		t.Errorf("request model should win: %q", got)
	}
	l, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := l.Config
	def := strings.Join(New(cfg.Harness.ClaudeCode).Command(harness.Request{}), " ")
	if def != "claude --print --output-format stream-json --verbose --permission-prompts none --permission-mode auto" {
		t.Errorf("default argv = %q", def)
	}
}

func TestRegistered(t *testing.T) {
	t.Parallel()
	l, err := config.Load(config.Sources{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := l.Config
	h, res, err := harness.ForStep(cfg, config.StepLoop)
	if err != nil || h.Name() != Name || res.Harness != Name {
		t.Fatalf("ForStep = %v, %+v, %v", h, res, err)
	}
	if _, ok := h.(*Harness); !ok {
		t.Errorf("harness is %T", h)
	}
	if _, err := harness.New("codex", cfg); err == nil {
		t.Error("unknown harness should fail")
	}
	if _, err := harness.NewInstaller(Name, cfg); err != nil {
		t.Errorf("installer: %v", err)
	}
}
