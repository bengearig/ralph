package mcpserver

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/workflow"
)

func registerPrompts(s *mcp.Server) {
	for _, w := range workflow.List() {
		s.AddPrompt(&mcp.Prompt{
			Name:        w.Name,
			Title:       "RALPH " + strings.ToUpper(w.Name[:1]) + w.Name[1:],
			Description: w.Description,
			Arguments:   []*mcp.PromptArgument{{Name: w.Argument, Description: w.ArgumentDescription}},
		}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			text, err := workflow.Render(w.Name, workflow.Data{Target: workflow.Neutral, Args: req.Params.Arguments[w.Argument]})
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
