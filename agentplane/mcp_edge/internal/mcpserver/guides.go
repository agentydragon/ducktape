package mcpserver

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionresult"
	"github.com/agentydragon/ducktape/agentplane/guides"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type getGuideInput struct {
	Name string `json:"name"`
}

func (t *tools) getGuide(ctx context.Context, input getGuideInput) (*mcp.CallToolResult, error) {
	ctx, cancel := context.WithTimeout(ctx, t.docsTimeout)
	defer cancel()
	guide, err := guides.Read(ctx, t.docsURL, input.Name)
	if errors.Is(err, guides.ErrUnknownGuide) {
		return nil, toolError(`Unknown guide; use get_guide(name="index") to discover the published guides.`)
	}
	if err != nil {
		return nil, toolError("Docs service unavailable; try again later.")
	}
	return actionresult.StructuredResult(guide)
}
