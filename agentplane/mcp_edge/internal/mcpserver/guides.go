package mcpserver

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionresult"
	"github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type getGuideInput struct {
	Path string `json:"path,omitempty"`
}

func (t *tools) getGuide(ctx context.Context, input getGuideInput) (*mcp.CallToolResult, error) {
	guide, err := t.docs.GetGuide(ctx, &docspb.GetGuideRequest{Path: input.Path})
	switch status.Code(err) {
	case codes.NotFound, codes.InvalidArgument:
		return nil, toolError(`Unknown guide; use get_guide() to discover the published guides.`)
	case codes.OK:
		return actionresult.StructuredResult(guide)
	default:
		return nil, toolError("Docs service unavailable; try again later.")
	}
}
