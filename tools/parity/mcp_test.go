package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bengearig/ralph/internal/testexec"
)

func buildFakeMCP(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds a program")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("no go tool: %v", err)
	}
	bin := filepath.Join(t.TempDir(), "fakemcp")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.CommandContext(t.Context(), goBin, "build", "-o", bin, "./testdata/fakemcp")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fakemcp: %v\n%s", err, out)
	}
	return bin
}

// writeScript writes an executable shell script and returns its path.
func writeScript(t *testing.T, name, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell")
	}
	path := filepath.Join(t.TempDir(), name)
	if err := testexec.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func hostEnv() []string { return []string{"PATH=" + os.Getenv("PATH")} }

func TestMCPInventory(t *testing.T) {
	t.Parallel()
	bin := buildFakeMCP(t)
	inv, err := collectMCP(t.Context(), bin, t.TempDir(), hostEnv(), initTimeout)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(readTestdata(t, "fakemcp.json"))
	if string(got) != want {
		t.Errorf("inventory =\n%s\nwant\n%s", got, want)
	}
}

func TestMCPInventoryOutFile(t *testing.T) {
	t.Parallel()
	bin := buildFakeMCP(t)
	out := filepath.Join(t.TempDir(), "mcp.json")
	var stderr bytes.Buffer
	args := []string{"mcp", "--binary", bin, "--project-dir", t.TempDir(), "--out", out}
	if code := run(t.Context(), args, nil, &stderr, hostEnv()); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	inv, err := readMCP(out)
	if err != nil {
		t.Fatal(err)
	}
	if inv.ServerName != "fakemcp" || len(inv.Tools) != 2 || len(inv.Prompts) != 1 || len(inv.Resources) != 1 {
		t.Errorf("inventory = %+v", inv)
	}
	if code := run(t.Context(), []string{"mcp", "--binary", bin}, nil, &stderr, nil); code != 2 {
		t.Errorf("missing flags exit %d", code)
	}
}

func TestMCPInventoryTimeout(t *testing.T) {
	t.Parallel()
	silent := writeScript(t, "silent", "[ \"$1\" = version ] && exit 0\nexec sleep 60\n")
	start := time.Now()
	_, err := collectMCP(t.Context(), silent, t.TempDir(), hostEnv(), 300*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not initialise within 300ms") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestMCPInventoryServerFailure(t *testing.T) {
	t.Parallel()
	failing := writeScript(t, "failing", "echo 'no project here' >&2\nexit 1\n")
	_, err := collectMCP(t.Context(), failing, t.TempDir(), hostEnv(), initTimeout)
	if err == nil || !strings.Contains(err.Error(), "no project here") {
		t.Errorf("err = %v", err)
	}
	if _, err := collectMCP(context.Background(), filepath.Join(t.TempDir(), "absent"), t.TempDir(), hostEnv(), initTimeout); err == nil {
		t.Error("a missing binary is accepted")
	}
}

func TestMCPVariantDiff(t *testing.T) {
	t.Parallel()
	bin := buildFakeMCP(t)
	variant := writeScript(t, "variant", "exec "+bin+" --variant \"$@\"\n")
	pi, err := collectMCP(t.Context(), bin, t.TempDir(), hostEnv(), initTimeout)
	if err != nil {
		t.Fatal(err)
	}
	ni, err := collectMCP(t.Context(), variant, t.TempDir(), hostEnv(), initTimeout)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range diffMCP(pi, ni, nil) {
		got[r.Key] = r.Kind
	}
	want := map[string]string{
		"mcp:tool lookup annotations":         kindChanged,
		"mcp:tool lookup input kind required": kindChanged,
		"mcp:tool lookup input kind enum":     kindChanged,
		"mcp:tool remove annotations":         kindChanged,
		"mcp:prompt summarise arg style":      kindOnlyNew,
		"mcp:resource fake://notes":           kindOnlyPoC,
		"mcp:resource fake://notes-v2":        kindOnlyNew,
	}
	if len(got) != len(want) {
		t.Errorf("rows = %v, want %v", got, want)
	}
	for k, kind := range want {
		if got[k] != kind {
			t.Errorf("row %q = %q, want %q (rows %v)", k, got[k], kind, got)
		}
	}
}

func prop(name, typ string, required bool) mcpProperty {
	return mcpProperty{Name: name, Type: typ, Required: required}
}

func tool(name string, input []mcpProperty) mcpTool {
	return mcpTool{Name: name, Description: "d", Annotations: mcpAnnotations{Destructive: true, OpenWorld: true}, Input: input, Output: outputNone}
}

func rowMap(rows []row) map[string]row {
	m := make(map[string]row, len(rows))
	for _, r := range rows {
		m[r.Key] = r
	}
	return m
}

func TestDiffMCPRows(t *testing.T) {
	t.Parallel()
	same := tool("same", []mcpProperty{prop("id", "string", true)})
	described := tool("described", nil)
	described.Description = "one wording"
	described.Title = "One"
	annotated := tool("annotated", nil)
	fields := tool("fields", []mcpProperty{
		prop("gone", "string", false),
		prop("kept", "string", false),
		prop("req", "string", false),
		{Name: "choice", Type: "string", Enum: []string{"a", "b"}},
	})
	withOutput := tool("with_output", nil)
	withOutput.Output = outputSchema
	withOutput.OutputFields = []mcpProperty{prop("old", "string", false), prop("shared", "string", true)}
	outputOnlyPoC := tool("output_poc", nil)
	outputOnlyPoC.Output = outputSchema
	outputOnlyNew := tool("output_new", nil)

	newAnnotated := annotated
	newAnnotated.Annotations.ReadOnly = true
	newDescribed := described
	newDescribed.Description = "another wording"
	newDescribed.Title = "Another"
	newFields := tool("fields", []mcpProperty{
		prop("added", "string", false),
		prop("kept", "integer", false),
		prop("req", "string", true),
		{Name: "choice", Type: "string", Enum: []string{"a", "c"}},
	})
	newWithOutput := tool("with_output", nil)
	newWithOutput.Output = outputSchema
	newWithOutput.OutputFields = []mcpProperty{prop("fresh", "string", false), prop("shared", "number", true)}
	newOutputOnlyPoC := tool("output_poc", nil)
	newOutputOnlyNew := tool("output_new", nil)
	newOutputOnlyNew.Output = outputSchema

	poc := mcpInventory{
		Tools:     []mcpTool{same, described, annotated, fields, withOutput, outputOnlyPoC, outputOnlyNew, tool("gone", nil)},
		Prompts:   []mcpPrompt{{Name: "p", Arguments: []mcpPromptArg{{Name: "a", Required: true}, {Name: "b"}}}, {Name: "old"}},
		Resources: []mcpResource{{URI: "r://a"}, {URI: "r://old"}},
	}
	next := mcpInventory{
		Tools:     []mcpTool{same, newDescribed, newAnnotated, newFields, newWithOutput, newOutputOnlyPoC, newOutputOnlyNew, tool("fresh", nil)},
		Prompts:   []mcpPrompt{{Name: "p", Arguments: []mcpPromptArg{{Name: "a"}, {Name: "c"}}}, {Name: "new"}},
		Resources: []mcpResource{{URI: "r://a"}, {URI: "r://new"}},
	}
	rows := rowMap(diffMCP(poc, next, nil))
	want := map[string]string{
		"mcp:tool gone":                           kindOnlyPoC,
		"mcp:tool fresh":                          kindOnlyNew,
		"mcp:tool annotated annotations":          kindChanged,
		"mcp:tool fields input gone":              kindOnlyPoC,
		"mcp:tool fields input added":             kindOnlyNew,
		"mcp:tool fields input kept type":         kindChanged,
		"mcp:tool fields input req required":      kindChanged,
		"mcp:tool fields input choice enum":       kindChanged,
		"mcp:tool with_output output old":         kindOnlyPoC,
		"mcp:tool with_output output fresh":       kindOnlyNew,
		"mcp:tool with_output output shared type": kindChanged,
		"mcp:tool output_poc output":              kindOnlyPoC,
		"mcp:tool output_new output":              kindOnlyNew,
		"mcp:prompt old":                          kindOnlyPoC,
		"mcp:prompt new":                          kindOnlyNew,
		"mcp:prompt p arg b":                      kindOnlyPoC,
		"mcp:prompt p arg c":                      kindOnlyNew,
		"mcp:prompt p arg a required":             kindChanged,
		"mcp:resource r://old":                    kindOnlyPoC,
		"mcp:resource r://new":                    kindOnlyNew,
	}
	for k, kind := range want {
		r, ok := rows[k]
		if !ok || r.Kind != kind {
			t.Errorf("row %q = %+v, want kind %s", k, r, kind)
		}
	}
	if len(rows) != len(want) {
		t.Errorf("rows = %v, want exactly %d (a description-only difference must give none)", keys(diffMCP(poc, next, nil)), len(want))
	}
	if r := rows["mcp:tool annotated annotations"]; !strings.Contains(r.PoC, "read-only=false") || !strings.Contains(r.New, "read-only=true") {
		t.Errorf("annotation row = %+v", r)
	}
}

func TestDiffMCPMap(t *testing.T) {
	t.Parallel()
	poc := mcpInventory{Tools: []mcpTool{tool("old_name", []mcpProperty{prop("oldf", "string", false)})}}
	next := mcpInventory{Tools: []mcpTool{tool("new_name", []mcpProperty{prop("newf", "integer", false)})}}
	if got := keys(diffMCP(poc, next, nil)); len(got) != 2 {
		t.Fatalf("unmapped rows = %v", got)
	}
	renames := renameMap{
		"mcp:tool old_name":            "mcp:tool new_name",
		"mcp:tool old_name input oldf": "mcp:tool new_name input newf",
	}
	got := diffMCP(poc, next, renames)
	if len(got) != 1 || got[0].Key != "mcp:tool new_name input newf type" {
		t.Errorf("mapped rows = %+v", got)
	}
}

func TestMCPNormalisation(t *testing.T) {
	t.Parallel()
	poc := mcpInventory{
		ServerName: "ralph",
		Tools:      []mcpTool{tool("mcp__ralph__status", []mcpProperty{{Name: "flavour", Type: "string", Enum: []string{"ralph", "x"}}})},
		Prompts:    []mcpPrompt{{Name: "/ralph:receive", Arguments: []mcpPromptArg{{Name: "ralph-arg", Required: true}}}, {Name: "ralph"}},
		Resources:  []mcpResource{{URI: "ralph://plan"}},
	}
	next := mcpInventory{
		ServerName: "ralph-next",
		Tools:      []mcpTool{tool("mcp__ralph-next__status", []mcpProperty{{Name: "flavour", Type: "string", Enum: []string{"x", "ralph-next"}}})},
		Prompts:    []mcpPrompt{{Name: "/ralph-next:receive", Arguments: []mcpPromptArg{{Name: "ralph-next-arg", Required: true}}}, {Name: "ralph-next"}},
		Resources:  []mcpResource{{URI: "ralph-next://plan"}},
	}
	if rows := diffMCP(poc, next, nil); len(rows) != 0 {
		t.Errorf("rows = %+v", rows)
	}
}

func TestDiffInstallRows(t *testing.T) {
	t.Parallel()
	poc := installInventory{
		Paths: []string{
			".claude/commands/ralph/receive.md", ".claude/commands/ralph/old.md", ".claude/settings.json",
			".mcp.json", ".ralph/config.yaml", ".ralph/ralph.db.pre-3-20261220T002526Z.bak", "CLAUDE.md", "poc-only.txt",
		},
		Servers:     []installServer{{Name: "ralph", Command: "ralph", Args: []string{"mcp"}}},
		Permissions: []string{"mcp__ralph"},
		Markers:     []string{"<!-- ralph:begin -->", "<!-- ralph:end -->"},
	}
	next := installInventory{
		Paths: []string{
			".claude/commands/ralph-next/receive.md", ".claude/commands/ralph-next/fresh.md", ".claude/settings.json",
			".mcp.json", ".ralph-next/config.yaml", ".ralph-next/ralph.db.pre-3-20270101T000000Z.bak", "CLAUDE.md", "new-only.txt",
		},
		Servers:     []installServer{{Name: "ralph-next", Command: "ralph-next", Args: []string{"mcp"}}},
		Permissions: []string{"mcp__ralph-next", "Bash(git:*)"},
		Markers:     []string{"<!-- ralph-next:begin -->"},
	}
	rows := rowMap(diffInstall(poc, next))
	want := map[string]string{
		"init:.claude/commands/ralph/old.md":   kindOnlyPoC,
		"init:.claude/commands/ralph/fresh.md": kindOnlyNew,
		"init:poc-only.txt":                    kindOnlyPoC,
		"init:new-only.txt":                    kindOnlyNew,
		"init:permission Bash(git:*)":          kindOnlyNew,
		"init:marker <!-- ralph:end -->":       kindOnlyPoC,
	}
	for k, kind := range want {
		if r, ok := rows[k]; !ok || r.Kind != kind {
			t.Errorf("row %q = %+v, want kind %s", k, r, kind)
		}
	}
	if len(rows) != len(want) {
		t.Errorf("rows = %v, want exactly %d", keys(diffInstall(poc, next)), len(want))
	}

	next.Servers[0].Args = []string{"mcp", "--x"}
	if r := rowMap(diffInstall(poc, next))["init:server ralph command"]; r.Kind != kindChanged || r.PoC != "ralph mcp" || r.New != "ralph mcp --x" {
		t.Errorf("server row = %+v", r)
	}
}

func TestRunDiffMCPAndInstall(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name string, v any) string {
		p := filepath.Join(dir, name)
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pm := write("pm.json", mcpInventory{Tools: []mcpTool{tool("a", nil)}})
	nm := write("nm.json", mcpInventory{})
	pi := write("pi.json", installInventory{Paths: []string{"x"}})
	ni := write("ni.json", installInventory{})

	var out, errOut bytes.Buffer
	args := []string{"diff", "--poc-mcp", pm, "--new-mcp", nm, "--poc-install", pi, "--new-install", ni}
	if code := run(t.Context(), args, &out, &errOut, nil); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	for _, key := range []string{"`mcp:tool a`", "`init:x`"} {
		if !strings.Contains(out.String(), key) {
			t.Errorf("no %s in %q", key, out.String())
		}
	}
	if code := run(t.Context(), []string{"diff", "--poc-mcp", pm}, &out, &errOut, nil); code != 2 {
		t.Errorf("unpaired --poc-mcp exit %d", code)
	}
	if code := run(t.Context(), []string{"diff", "--poc-install", pi}, &out, &errOut, nil); code != 2 {
		t.Errorf("unpaired --poc-install exit %d", code)
	}
}
