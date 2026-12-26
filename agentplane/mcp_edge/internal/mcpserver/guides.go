package mcpserver

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionresult"
	"github.com/agentydragon/ducktape/agentplane/guides"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type getGuideInput struct {
	Path string `json:"path,omitempty"`
}

func (t *tools) getGuide(ctx context.Context, input getGuideInput) (*mcp.CallToolResult, error) {
	ctx, cancel := context.WithTimeout(ctx, t.docsTimeout)
	defer cancel()
	if input.Path == "" {
		input.Path = guides.Index
	}
	guide, err := guides.Read(ctx, t.docsURL, input.Path)
	if errors.Is(err, guides.ErrUnknownGuide) {
		return nil, toolError(`Unknown guide; use get_guide() to discover the published guides.`)
	}
	if err != nil {
		return nil, toolError("Docs service unavailable; try again later.")
	}
	return actionresult.StructuredResult(guide)
}
