package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/service"
)

type statusIn struct {
	InitiativeID    string `json:"initiative_id,omitempty" jsonschema:"only this initiative"`
	IncludeArchived bool   `json:"include_archived,omitempty" jsonschema:"also include archived initiatives and documents, and their contents"`
}

func (t *tools) status(ctx context.Context, _ *mcp.CallToolRequest, in statusIn) (*mcp.CallToolResult, service.StatusView, error) {
	iID, err := parseOptionalID(domain.KindInitiative, in.InitiativeID)
	if err != nil {
		return nil, service.StatusView{}, err
	}
	v, err := t.svc.Status(ctx, iID, service.ListOptions{IncludeArchived: in.IncludeArchived})
	return nil, v, t.toolError(err)
}
