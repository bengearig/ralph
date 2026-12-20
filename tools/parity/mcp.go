package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// initTimeout bounds how long a server may take to initialise.
const initTimeout = 10 * time.Second

const (
	outputNone   = "none"
	outputSchema = "schema"
)

type mcpInventory struct {
	BinaryVersion string        `json:"binary_version"`
	ServerName    string        `json:"server_name"`
	Tools         []mcpTool     `json:"tools"`
	Prompts       []mcpPrompt   `json:"prompts"`
	Resources     []mcpResource `json:"resources"`
}

type mcpTool struct {
	Name         string         `json:"name"`
	Title        string         `json:"title"`
	Description  string         `json:"description"`
	Annotations  mcpAnnotations `json:"annotations"`
	Input        []mcpProperty  `json:"input"`
	Output       string         `json:"output"`
	OutputFields []mcpProperty  `json:"output_fields,omitempty"`
}

// mcpAnnotations holds the effective hints: an absent destructive or
// open-world hint is recorded as the protocol default, true.
type mcpAnnotations struct {
	ReadOnly    bool `json:"read_only"`
	Destructive bool `json:"destructive"`
	Idempotent  bool `json:"idempotent"`
	OpenWorld   bool `json:"open_world"`
}

type mcpProperty struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Required bool     `json:"required"`
	Enum     []string `json:"enum,omitempty"`
	Items    string   `json:"items,omitempty"`
}

type mcpPrompt struct {
	Name      string         `json:"name"`
	Arguments []mcpPromptArg `json:"arguments"`
}

type mcpPromptArg struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
}

type mcpResource struct {
	URI string `json:"uri"`
}

type schemaDoc struct {
	Type       any                  `json:"type"`
	Properties map[string]schemaDoc `json:"properties"`
	Required   []string             `json:"required"`
	Enum       []any                `json:"enum"`
	Items      *schemaDoc           `json:"items"`
}

func schemaType(t any) string {
	switch v := t.(type) {
	case string:
		return v
	case []any:
		parts := make([]string, 0, len(v))
		for _, e := range v {
			if s, ok := e.(string); ok {
				parts = append(parts, s)
			}
		}
		sort.Strings(parts)
		if len(parts) > 0 {
			return strings.Join(parts, ", ")
		}
	}
	return "any"
}

func enumStrings(values []any) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, v := range values {
		if s, ok := v.(string); ok {
			out = append(out, s)
			continue
		}
		b, _ := json.Marshal(v)
		out = append(out, string(b))
	}
	sort.Strings(out)
	return out
}

// flattenSchema lists the top-level properties of a JSON schema, sorted by name.
func flattenSchema(schema any) ([]mcpProperty, error) {
	props := []mcpProperty{}
	if schema == nil {
		return props, nil
	}
	data, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	var doc schemaDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse schema: %w", err)
	}
	required := make(map[string]bool, len(doc.Required))
	for _, r := range doc.Required {
		required[r] = true
	}
	for name, p := range doc.Properties {
		prop := mcpProperty{Name: name, Type: schemaType(p.Type), Required: required[name], Enum: enumStrings(p.Enum)}
		if p.Items != nil {
			prop.Items = schemaType(p.Items.Type)
		}
		props = append(props, prop)
	}
	sort.Slice(props, func(i, j int) bool { return props[i].Name < props[j].Name })
	return props, nil
}

func toolInventory(t *mcp.Tool) (mcpTool, error) {
	out := mcpTool{
		Name:        t.Name,
		Title:       t.Title,
		Description: t.Description,
		Annotations: mcpAnnotations{Destructive: true, OpenWorld: true},
		Output:      outputNone,
	}
	if a := t.Annotations; a != nil {
		out.Annotations.ReadOnly = a.ReadOnlyHint
		out.Annotations.Idempotent = a.IdempotentHint
		if a.DestructiveHint != nil {
			out.Annotations.Destructive = *a.DestructiveHint
		}
		if a.OpenWorldHint != nil {
			out.Annotations.OpenWorld = *a.OpenWorldHint
		}
		if out.Title == "" {
			out.Title = a.Title
		}
	}
	var err error
	if out.Input, err = flattenSchema(t.InputSchema); err != nil {
		return out, fmt.Errorf("tool %s input schema: %w", t.Name, err)
	}
	if t.OutputSchema != nil {
		out.Output = outputSchema
		if out.OutputFields, err = flattenSchema(t.OutputSchema); err != nil {
			return out, fmt.Errorf("tool %s output schema: %w", t.Name, err)
		}
	}
	return out, nil
}

// collectMCP starts "<binary> mcp" in projectDir with a minimal environment
// and inventories what the server offers over stdio.
func collectMCP(ctx context.Context, binary, projectDir string, parent []string, timeout time.Duration) (mcpInventory, error) {
	inv := mcpInventory{BinaryVersion: "unknown", Tools: []mcpTool{}, Prompts: []mcpPrompt{}, Resources: []mcpResource{}}
	home, err := os.MkdirTemp("", "parity-home-")
	if err != nil {
		return inv, err
	}
	defer func() { _ = os.RemoveAll(home) }()

	env := minimalEnv(parent, home)
	if out, err := (runner{binary: binary, env: env, cwd: projectDir}).run(ctx, "version"); err == nil {
		if v := firstLine(out); v != "" {
			inv.BinaryVersion = v
		}
	}

	procCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(procCtx, binary, "mcp")
	cmd.Dir = projectDir
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &limitedWriter{w: &stderr, left: 4096}

	var timedOut atomic.Bool
	timer := time.AfterFunc(timeout, func() {
		timedOut.Store(true)
		cancel()
	})
	client := mcp.NewClient(&mcp.Implementation{Name: "parity", Version: "0"}, nil)
	session, err := client.Connect(procCtx, &mcp.CommandTransport{Command: cmd, TerminateDuration: time.Second}, nil)
	timer.Stop()
	if err != nil && timedOut.Load() {
		return mcpInventory{}, fmt.Errorf("server did not initialise within %s%s", timeout, stderrNote(&stderr))
	}
	if err != nil {
		return mcpInventory{}, fmt.Errorf("connect to %s mcp: %w%s", binary, err, stderrNote(&stderr))
	}
	defer func() { _ = session.Close() }()

	init := session.InitializeResult()
	if init == nil {
		return mcpInventory{}, errors.New("server sent no initialize result")
	}
	if init.ServerInfo != nil {
		inv.ServerName = init.ServerInfo.Name
	}
	caps := init.Capabilities
	if caps == nil {
		caps = &mcp.ServerCapabilities{}
	}

	if caps.Tools != nil {
		for t, err := range session.Tools(ctx, nil) {
			if err != nil {
				return mcpInventory{}, fmt.Errorf("list tools: %w", err)
			}
			tool, err := toolInventory(t)
			if err != nil {
				return mcpInventory{}, err
			}
			inv.Tools = append(inv.Tools, tool)
		}
	}
	if caps.Prompts != nil {
		for p, err := range session.Prompts(ctx, nil) {
			if err != nil {
				return mcpInventory{}, fmt.Errorf("list prompts: %w", err)
			}
			prompt := mcpPrompt{Name: p.Name, Arguments: []mcpPromptArg{}}
			for _, a := range p.Arguments {
				prompt.Arguments = append(prompt.Arguments, mcpPromptArg{Name: a.Name, Required: a.Required})
			}
			sort.Slice(prompt.Arguments, func(i, j int) bool { return prompt.Arguments[i].Name < prompt.Arguments[j].Name })
			inv.Prompts = append(inv.Prompts, prompt)
		}
	}
	if caps.Resources != nil {
		for r, err := range session.Resources(ctx, nil) {
			if err != nil {
				return mcpInventory{}, fmt.Errorf("list resources: %w", err)
			}
			inv.Resources = append(inv.Resources, mcpResource{URI: r.URI})
		}
		for r, err := range session.ResourceTemplates(ctx, nil) {
			if err != nil {
				return mcpInventory{}, fmt.Errorf("list resource templates: %w", err)
			}
			inv.Resources = append(inv.Resources, mcpResource{URI: r.URITemplate})
		}
	}
	sort.Slice(inv.Tools, func(i, j int) bool { return inv.Tools[i].Name < inv.Tools[j].Name })
	sort.Slice(inv.Prompts, func(i, j int) bool { return inv.Prompts[i].Name < inv.Prompts[j].Name })
	sort.Slice(inv.Resources, func(i, j int) bool { return inv.Resources[i].URI < inv.Resources[j].URI })
	return inv, nil
}

// limitedWriter keeps the first bytes written and discards the rest, so a
// chatty server cannot grow the buffer.
type limitedWriter struct {
	w    io.Writer
	left int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	n := len(p)
	if l.left <= 0 {
		return n, nil
	}
	if len(p) > l.left {
		p = p[:l.left]
	}
	l.left -= len(p)
	_, err := l.w.Write(p)
	return n, err
}

func stderrNote(b *bytes.Buffer) string {
	if msg := firstLine(b.String()); msg != "" {
		return ": " + msg
	}
	return ""
}

func writeMCP(path string, inv mcpInventory) error {
	data, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func readMCP(path string) (mcpInventory, error) {
	var inv mcpInventory
	data, err := os.ReadFile(path)
	if err != nil {
		return inv, err
	}
	if err := json.Unmarshal(data, &inv); err != nil {
		return inv, fmt.Errorf("parse %s: %w", path, err)
	}
	return inv, nil
}

func runMCP(ctx context.Context, args []string, stderr io.Writer, environ []string) error {
	fs := newFlagSet("mcp", stderr)
	binary := fs.String("binary", "", "path of the binary to run")
	projectDir := fs.String("project-dir", "", "initialised project directory to run the server in")
	out := fs.String("out", "", "file to write the JSON inventory to")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if *binary == "" || *projectDir == "" || *out == "" || fs.NArg() > 0 {
		return usageError{"mcp needs --binary, --project-dir and --out"}
	}
	inv, err := collectMCP(ctx, *binary, *projectDir, environ, initTimeout)
	if err != nil {
		return err
	}
	return writeMCP(*out, inv)
}
