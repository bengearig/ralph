package mcpserver

import (
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/workflow"
)

func promptText(t *testing.T, res *mcp.GetPromptResult) string {
	t.Helper()
	if len(res.Messages) != 1 || res.Messages[0].Role != "user" {
		t.Fatalf("messages = %+v, want one user message", res.Messages)
	}
	tc, ok := res.Messages[0].Content.(*mcp.TextContent)
	if !ok {
		t.Fatalf("content is %T, want text", res.Messages[0].Content)
	}
	return tc.Text
}

func TestPromptsServed(t *testing.T) {
	t.Parallel()
	cs := connect(t, newTestService(t), "test", Options{})
	ctx := t.Context()

	res, err := cs.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := workflow.List()
	if len(res.Prompts) != len(want) || len(want) != 6 {
		t.Fatalf("got %d prompts, want %d", len(res.Prompts), len(want))
	}
	for _, w := range want {
		i := slices.IndexFunc(res.Prompts, func(p *mcp.Prompt) bool { return p.Name == w.Name })
		if i < 0 {
			t.Fatalf("prompt %q not served", w.Name)
		}
		p := res.Prompts[i]
		if p.Title != "RALPH "+string(w.Name[0]-32)+w.Name[1:] || p.Description != w.Description {
			t.Errorf("%s: title %q, description %q", w.Name, p.Title, p.Description)
		}
		if len(p.Arguments) != 1 || p.Arguments[0].Name != w.Argument || p.Arguments[0].Description != w.ArgumentDescription || p.Arguments[0].Required {
			t.Errorf("%s: arguments = %+v", w.Name, p.Arguments)
		}
	}

	got, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "articulate", Arguments: map[string]string{"scope": "M-3"}})
	if err != nil {
		t.Fatal(err)
	}
	exp, err := workflow.Render("articulate", workflow.Data{Target: workflow.Neutral, Args: "M-3"})
	if err != nil {
		t.Fatal(err)
	}
	if text := promptText(t, got); text != exp {
		t.Errorf("articulate with M-3 differs from Render")
	}

	got, err = cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "articulate"})
	if err != nil {
		t.Fatal(err)
	}
	if text := promptText(t, got); !strings.Contains(text, "(none given)") {
		t.Error("no-argument prompt lacks (none given)")
	}

	got, err = cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "import", Arguments: map[string]string{"paths": "docs"}})
	if err != nil {
		t.Fatal(err)
	}
	exp, err = workflow.Render("import", workflow.Data{Target: workflow.Neutral, Args: "docs"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 1 || promptText(t, got) != exp {
		t.Errorf("import with docs differs from Render")
	}

	got, err = cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "reconcile", Arguments: map[string]string{"milestone": "M-3"}})
	if err != nil {
		t.Fatal(err)
	}
	exp, err = workflow.Render("reconcile", workflow.Data{Target: workflow.Neutral, Args: "M-3"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 1 || promptText(t, got) != exp {
		t.Errorf("reconcile with M-3 differs from Render")
	}
	if i := slices.IndexFunc(res.Prompts, func(p *mcp.Prompt) bool { return p.Name == "reconcile" }); i < 0 || len(res.Prompts[i].Arguments) != 1 || res.Prompts[i].Arguments[0].Name != "milestone" {
		t.Error("reconcile prompt lacks the optional milestone argument")
	}

	if _, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "nope"}); err == nil {
		t.Error("unknown prompt: want error")
	}
}
