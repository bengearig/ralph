package mcpserver

import (
	"context"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/workflow"
)

// promptNeeds is what the tools of each workflow's prompt need beyond reading.
// A workflow that is not listed is served only with every capability, so that it
// cannot reach a hosted endpoint by default.
var promptNeeds = map[string][]capability{
	"articulate": {capWrite},
	"import":     {capWrite, capCheckout},
	"receive":    {capWrite},
	"reconcile":  {capCheckout},
	"search":     {},
	"status":     {},
}

func registerPrompts(ts toolset, opts Options) {
	for _, w := range workflow.List() {
		needs, listed := promptNeeds[w.Name]
		if !listed {
			needs = []capability{capWrite, capCheckout}
		}
		if slices.ContainsFunc(needs, func(c capability) bool { return !ts.offers(c) }) {
			continue
		}
		ts.server.AddPrompt(&mcp.Prompt{
			Name:        w.Name,
			Title:       "RALPH " + strings.ToUpper(w.Name[:1]) + w.Name[1:],
			Description: w.Description,
			Arguments:   []*mcp.PromptArgument{{Name: w.Argument, Description: w.ArgumentDescription}},
		}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			data := workflow.Data{Target: workflow.Neutral, Args: req.Params.Arguments[w.Argument]}
			if opts.Hosted {
				data.Target, data.ReadOnly, data.Project = workflow.Hosted, opts.NoWrite, opts.ProjectSlug
			}
			text, err := workflow.Render(w.Name, data)
			if err != nil {
				return nil, err
			}
			return &mcp.GetPromptResult{
				Description: w.Description,
				Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: text}}},
			}, nil
		})
	}
}
