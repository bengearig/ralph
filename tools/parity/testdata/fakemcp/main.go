// Command fakemcp is a small MCP server that the parity tests inventory.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	variant := false
	hang := false
	for _, a := range os.Args[1:] {
		switch a {
		case "mcp":
		case "--variant":
			variant = true
		case "--hang":
			hang = true
		case "version":
			fmt.Println("fakemcp 1.0")
			return
		default:
			log.Fatalf("unknown argument %q", a)
		}
	}
	if hang {
		select {}
	}
	if err := newServer(variant).Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

func ptr[T any](v T) *T { return &v }

func echo(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
}

func newServer(variant bool) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "fakemcp", Version: "1.0"}, nil)

	lookupInput := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"id":    map[string]any{"type": "string", "description": "the id"},
			"kind":  map[string]any{"type": "string", "enum": []any{"b", "a"}},
			"tags":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"limit": map[string]any{"type": []any{"integer", "null"}},
		},
		"required": []any{"id"},
	}
	lookupOutput := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"found": map[string]any{"type": "boolean"},
			"name":  map[string]any{"type": "string"},
		},
		"required": []any{"found"},
	}
	lookup := &mcp.Tool{
		Name:         "lookup",
		Title:        "Look something up",
		Description:  "Looks something up.",
		InputSchema:  lookupInput,
		OutputSchema: lookupOutput,
		Annotations:  &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: ptr(false)},
	}
	remove := &mcp.Tool{
		Name:        "remove",
		Description: "Removes something.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}},
	}
	if variant {
		lookupInput["properties"].(map[string]any)["kind"] = map[string]any{"type": "string", "enum": []any{"a", "c"}}
		lookupInput["required"] = []any{"id", "kind"}
		lookup.Description = "Looks something up, differently."
		lookup.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)}
		remove.Annotations = &mcp.ToolAnnotations{DestructiveHint: ptr(false)}
	}
	s.AddTool(lookup, echo)
	s.AddTool(remove, echo)

	args := []*mcp.PromptArgument{{Name: "topic", Required: true}}
	if variant {
		args = append(args, &mcp.PromptArgument{Name: "style"})
	}
	s.AddPrompt(&mcp.Prompt{Name: "summarise", Description: "Summarises.", Arguments: args},
		func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: strings.TrimSpace(req.Params.Arguments["topic"])}}}}, nil
		})

	uri := "fake://notes"
	if variant {
		uri = "fake://notes-v2"
	}
	s.AddResource(&mcp.Resource{Name: "notes", URI: uri}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, Text: "notes"}}}, nil
	})
	return s
}
