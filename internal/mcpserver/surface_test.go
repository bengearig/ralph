package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/drift"
)

var update = flag.Bool("update", false, "rewrite testdata goldens")

// TestStdioSurfaceMatchesGolden pins what a client of `ralph mcp` is offered.
func TestStdioSurfaceMatchesGolden(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	path := filepath.Join("testdata", "stdio.golden")
	for _, c := range []struct {
		name      string
		connected bool
	}{{name: "local"}, {name: "connected clone", connected: true}} {
		got := surface(t, connect(t, svc, "dev", Options{
			Connected:          c.connected,
			ConfirmOutline:     true,
			ProjectRoot:        t.TempDir(),
			ImportMaxFileBytes: 1 << 20,
			DriftInput: func(context.Context, int64) (drift.Input, error) {
				return drift.Input{}, errors.New("not called")
			},
		}))
		if *update && !c.connected {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%v (run go test ./internal/mcpserver -update)", err)
		}
		if got != string(want) {
			t.Errorf("%s: the stdio surface differs from %s (run go test ./internal/mcpserver -update)\n%s",
				c.name, path, firstDifference(got, string(want)))
		}
	}
}

// surface writes out the instructions, tools and prompts a client is offered.
func surface(t *testing.T, cs *mcp.ClientSession) string {
	t.Helper()
	ctx := t.Context()
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	section := func(title string, v any) {
		fmt.Fprintf(&out, "=== %s\n", title)
		if err := enc.Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	fmt.Fprintf(&out, "=== instructions\n%s\n", cs.InitializeResult().Instructions)

	var tools []*mcp.Tool
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		tools = append(tools, tool)
	}
	slices.SortFunc(tools, func(a, b *mcp.Tool) int { return strings.Compare(a.Name, b.Name) })
	for _, tool := range tools {
		section("tool "+tool.Name, tool)
	}

	var prompts []*mcp.Prompt
	for p, err := range cs.Prompts(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		prompts = append(prompts, p)
	}
	slices.SortFunc(prompts, func(a, b *mcp.Prompt) int { return strings.Compare(a.Name, b.Name) })
	for _, p := range prompts {
		section("prompt "+p.Name, p)
		if len(p.Arguments) != 1 {
			t.Fatalf("%s: arguments = %+v, want one", p.Name, p.Arguments)
		}
		render := func(args map[string]string) *mcp.GetPromptResult {
			res, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: p.Name, Arguments: args})
			if err != nil {
				t.Fatal(err)
			}
			return res
		}
		bare := render(nil)
		text := promptText(t, bare)
		fmt.Fprintf(&out, "--- result description\n%s\n--- text\n%s\n", bare.Description, text)

		const none, sample = "(none given)", "SAMPLE ARGUMENT"
		given := promptText(t, render(map[string]string{p.Arguments[0].Name: sample}))
		if !strings.Contains(text, none) || given != strings.ReplaceAll(text, none, sample) {
			t.Errorf("%s: an argument must take the place of %q and change nothing else", p.Name, none)
		}
	}
	return out.String()
}

func firstDifference(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	section := ""
	for i := range max(len(g), len(w)) {
		var gl, wl string
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if gl != wl || i >= len(g) || i >= len(w) {
			return fmt.Sprintf("first difference at line %d, under %q:\n got: %s\nwant: %s", i+1, section, gl, wl)
		}
		if strings.HasPrefix(gl, "=== ") {
			section = gl
		}
	}
	return "no difference"
}
