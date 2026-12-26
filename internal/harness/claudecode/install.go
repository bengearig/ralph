// Package claudecode wires Claude Code into a project.
package claudecode

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"text/template"

	"github.com/bengearig/ralph/internal/config"
	"github.com/bengearig/ralph/internal/harness"
	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/workflow"
)

//go:embed templates
var templates embed.FS

const (
	// ServerName is the key under mcpServers.
	ServerName = names.MCPServerName
	// PermissionRule allows every tool from the MCP server.
	PermissionRule = "mcp__" + ServerName

	ignoredNote = "ignored by init.ignore"
)

// Name is the harness's config identifier.
const Name = config.HarnessClaudeCode

// Harness runs Claude Code headlessly and installs ralph into a project for
// it.
type Harness struct {
	cfg config.ClaudeCodeConfig
	// earlier maps command file names to digests of shipped versions.
	earlier map[string][]string
}

func init() {
	harness.RegisterInstaller(Name, func(*config.Config) (harness.Installer, error) {
		return &Harness{earlier: shippedCommands}, nil
	})
}

// Install registers the MCP server, allows its tools, adds the CLAUDE.md
// section, and installs the workflow commands. It is idempotent; with
// opts.DryRun it reports the same changes and writes nothing.
func (h *Harness) Install(root string, opts harness.InstallOptions) ([]harness.Change, error) {
	var changes []harness.Change
	steps := []func() (harness.Change, error){
		func() (harness.Change, error) { return installMCP(root, opts) },
		func() (harness.Change, error) { return installPermission(root, opts) },
		func() (harness.Change, error) { return installClaudeMD(root, opts) },
	}
	for _, step := range steps {
		c, err := step()
		if err != nil {
			return changes, err
		}
		changes = append(changes, c)
	}
	cmds, err := h.installCommands(root, opts)
	return append(changes, cmds...), err
}

func newChange(root, p string, opts harness.InstallOptions) (harness.Change, bool) {
	c := harness.Change{Path: relSlash(root, p)}
	if slices.Contains(opts.Ignore, c.Path) {
		c.Action = harness.Unchanged
		c.Note = ignoredNote
		return c, true
	}
	return c, false
}

func relSlash(root, p string) string {
	r, err := filepath.Rel(root, p)
	if err != nil {
		r = p
	}
	return filepath.ToSlash(r)
}

func writeFile(p string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

// readJSONObject reads a JSON object file; a missing or blank file yields an
// empty object. Anything else that is not an object is an error.
func readJSONObject(p, display string) (obj map[string]any, existed bool, err error) {
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]any{}, true, nil
	}
	if err := json.Unmarshal(data, &obj); err != nil || obj == nil {
		if err == nil {
			err = errors.New("value is null")
		}
		return nil, true, fmt.Errorf("%s is not a JSON object; fix or remove it and rerun: %w", display, err)
	}
	return obj, true, nil
}

func writeJSON(p string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(p, append(data, '\n'))
}

func childObject(parent map[string]any, key, file string) (map[string]any, error) {
	v, ok := parent[key]
	if !ok || v == nil {
		m := map[string]any{}
		parent[key] = m
		return m, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: %q must be a JSON object", file, key)
	}
	return m, nil
}

func writeAction(existed bool) string {
	if existed {
		return harness.Updated
	}
	return harness.Created
}

func installMCP(root string, opts harness.InstallOptions) (harness.Change, error) {
	p := filepath.Join(root, ".mcp.json")
	c, skip := newChange(root, p, opts)
	if skip {
		return c, nil
	}
	obj, existed, err := readJSONObject(p, c.Path)
	if err != nil {
		return c, err
	}
	servers, err := childObject(obj, "mcpServers", c.Path)
	if err != nil {
		return c, err
	}
	want := map[string]any{"type": "stdio", "command": opts.Command(), "args": []any{"mcp"}}
	if cur, ok := servers[ServerName]; ok {
		if reflect.DeepEqual(cur, want) || (opts.KeepMCPCommand && isStdioMCP(cur)) {
			c.Action = harness.Unchanged
			return c, nil
		}
		if !opts.Force {
			c.Action = harness.Skipped
			c.Note = "a different " + ServerName + " server entry exists; use --force to replace it"
			return c, nil
		}
	}
	servers[ServerName] = want
	c.Action = writeAction(existed)
	if opts.DryRun {
		return c, nil
	}
	return c, writeJSON(p, obj)
}

func isStdioMCP(entry any) bool {
	m, ok := entry.(map[string]any)
	return ok && m["type"] == "stdio" && reflect.DeepEqual(m["args"], []any{"mcp"})
}

func installPermission(root string, opts harness.InstallOptions) (harness.Change, error) {
	p := filepath.Join(root, ".claude", "settings.json")
	c, skip := newChange(root, p, opts)
	if skip {
		return c, nil
	}
	obj, existed, err := readJSONObject(p, c.Path)
	if err != nil {
		return c, err
	}
	perms, err := childObject(obj, "permissions", c.Path)
	if err != nil {
		return c, err
	}
	var allow []any
	switch v := perms["allow"].(type) {
	case nil:
	case []any:
		allow = v
	default:
		return c, fmt.Errorf("%s: permissions.allow must be an array", c.Path)
	}
	if slices.Contains(allow, any(PermissionRule)) {
		c.Action = harness.Unchanged
		return c, nil
	}
	perms["allow"] = append(allow, PermissionRule)
	c.Action = writeAction(existed)
	if opts.DryRun {
		return c, nil
	}
	return c, writeJSON(p, obj)
}

// ClaudeMDSection returns the managed CLAUDE.md block, markers included.
func ClaudeMDSection() string {
	raw, err := templates.ReadFile("templates/claude-md-section.md")
	if err != nil {
		panic(err)
	}
	t, err := template.New("claude-md-section").Parse(string(raw))
	if err != nil {
		panic(err)
	}
	var buf bytes.Buffer
	data := struct{ Server, ToolPrefix, Namespace, Binary string }{
		Server:     names.MCPServerName,
		ToolPrefix: names.ToolName(""),
		Namespace:  names.CommandNamespace,
		Binary:     names.Binary,
	}
	if err := t.Execute(&buf, data); err != nil {
		panic(err)
	}
	return names.ClaudeMDBegin + "\n" + strings.TrimRight(buf.String(), "\n") + "\n" + names.ClaudeMDEnd + "\n"
}

func installClaudeMD(root string, opts harness.InstallOptions) (harness.Change, error) {
	p := filepath.Join(root, "CLAUDE.md")
	c, skip := newChange(root, p, opts)
	if skip {
		return c, nil
	}
	section := ClaudeMDSection()
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		c.Action = harness.Created
		if opts.DryRun {
			return c, nil
		}
		return c, writeFile(p, []byte(section))
	}
	if err != nil {
		return c, err
	}
	content := string(data)
	begin := strings.Index(content, names.ClaudeMDBegin)
	end := strings.Index(content, names.ClaudeMDEnd)
	var updated string
	switch {
	case begin < 0 && end < 0:
		switch {
		case content == "":
		case strings.HasSuffix(content, "\n"):
			content += "\n"
		default:
			content += "\n\n"
		}
		updated = content + section
	case begin >= 0 && end > begin &&
		strings.Count(content, names.ClaudeMDBegin) == 1 && strings.Count(content, names.ClaudeMDEnd) == 1:
		tail := strings.TrimPrefix(content[end+len(names.ClaudeMDEnd):], "\n")
		updated = content[:begin] + section + tail
	default:
		return c, fmt.Errorf("%s has unbalanced %s / %s markers; fix them and rerun", c.Path, names.ClaudeMDBegin, names.ClaudeMDEnd)
	}
	if updated == string(data) {
		c.Action = harness.Unchanged
		return c, nil
	}
	c.Action = harness.Updated
	if opts.DryRun {
		return c, nil
	}
	return c, writeFile(p, []byte(updated))
}

func (h *Harness) installCommands(root string, opts harness.InstallOptions) ([]harness.Change, error) {
	dir := filepath.Join(root, ".claude", "commands", names.CommandNamespace)
	var changes []harness.Change
	for _, w := range workflow.List() {
		file := w.Name + ".md"
		want, err := workflow.RenderCommand(w.Name)
		if err != nil {
			return changes, err
		}
		p := filepath.Join(dir, file)
		c, skip := newChange(root, p, opts)
		if skip {
			changes = append(changes, c)
			continue
		}
		cur, err := os.ReadFile(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			c.Action = harness.Created
		case err != nil:
			return changes, err
		case bytes.Equal(normalizeEOL(cur), normalizeEOL(want)):
			c.Action = harness.Unchanged
		case shippedEarlier(h.earlier, file, cur):
			c.Action = harness.Updated
			c.Note = "updated from an earlier ralph version"
		case opts.Force:
			c.Action = harness.Updated
		default:
			c.Action = harness.Skipped
			c.Note = "locally modified; use --force to overwrite"
		}
		if !opts.DryRun && (c.Action == harness.Created || c.Action == harness.Updated) {
			if err := writeFile(p, want); err != nil {
				return changes, err
			}
		}
		changes = append(changes, c)
	}
	return changes, nil
}
