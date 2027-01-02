package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionresult"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const waitForActionName = "wait_for_action"

type waitForActionInput struct {
	RequestID      *string `json:"request_id,omitempty"`
	IdempotencyKey *string `json:"idempotency_key,omitempty"`
	Until          string  `json:"until,omitempty"`
	WaitSeconds    float64 `json:"wait_seconds,omitempty"`
}

type waitForActionResult struct {
	ActionRequest json.RawMessage `json:"action_request"`
}

func (t *tools) addWaitForAction(server *mcp.Server) {
	tool := &mcp.Tool{
		Name:  waitForActionName,
		Title: "Wait for an Action",
		Description: "Read your Action receipt by request ID or by the original idempotency key. " +
			"Supply exactly one of request_id or idempotency_key. Use wait_seconds to wait for a decision or a terminal state; zero reads once. " +
			"A timeout returns the latest receipt. Read action_request in the last text block; without native result blocks, the same JSON is also in structuredContent. " +
			"When native result blocks come first, the original error flag is preserved and action_request omits execution.result. " +
			"Check the receipt state before starting dependent work. This tool does not submit or cancel an Action.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"request_id":      map[string]any{"type": "string", "format": "uuid"},
				"idempotency_key": map[string]any{"type": "string", "minLength": 1},
				"until":           map[string]any{"type": "string", "enum": []string{pb.WatchUntil_WATCH_UNTIL_DECISION.String(), pb.WatchUntil_WATCH_UNTIL_TERMINAL.String()}, "default": pb.WatchUntil_WATCH_UNTIL_TERMINAL.String()},
				"wait_seconds":    map[string]any{"type": "number", "minimum": 0, "maximum": t.maxWaitSeconds, "default": 0},
			},
		},
	}
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, input waitForActionInput) (*mcp.CallToolResult, any, error) {
		result, err := t.waitForAction(ctx, input)
		if err != nil {
			return nil, nil, toolFailure(ctx, t.logger, tool.Name, err)
		}
		return result, nil, nil
	})
}

func (t *tools) waitForAction(ctx context.Context, input waitForActionInput) (*mcp.CallToolResult, error) {
	// The existing receipt reader takes the legacy wait options. Keep those
	// names out of this tool's schema while its receipt reader is shared.
	var until string
	switch input.Until {
	case pb.WatchUntil_WATCH_UNTIL_DECISION.String():
		until = "decision"
	case "", pb.WatchUntil_WATCH_UNTIL_TERMINAL.String():
		until = "terminal"
	default:
		return nil, toolError("until must be WATCH_UNTIL_DECISION or WATCH_UNTIL_TERMINAL")
	}
	request, err := t.namedReceipt(ctx, namedRequest{
		RequestID: input.RequestID, IdempotencyKey: input.IdempotencyKey,
		Wait: waitOptions{WaitSeconds: input.WaitSeconds, WaitUntil: until},
	})
	if err != nil {
		return nil, err
	}
	if request == nil {
		return nil, errors.New("core answered without an Action receipt")
	}
	var result *mcp.CallToolResult
	if request.GetState() == pb.ActionState_ACTION_STATE_SUCCEEDED && request.GetExecution().GetResult() != nil {
		result = t.relayWaitMCPResult(ctx, request)
	}
	relay := result != nil && len(result.Content) != 0
	if relay {
		request = proto.CloneOf(request)
		request.Execution.Result = nil
	}
	receipt, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("encode Action receipt: %w", err)
	}
	reply, err := actionresult.StructuredResult(waitForActionResult{ActionRequest: receipt})
	if err != nil {
		return nil, fmt.Errorf("encode wait reply: %w", err)
	}
	if relay {
		// Gotcha: Claude Code prefers structuredContent to native content blocks on successful replies.
		reply.StructuredContent = nil
		reply.Content = append(result.Content, reply.Content...)
		reply.IsError = result.IsError
	}
	return reply, nil
}

func (t *tools) relayWaitMCPResult(ctx context.Context, request *pb.ActionRequest) *mcp.CallToolResult {
	// Older receipts have no result format. Use the executor kind, as the current result tool does.
	// A missing catalog entry or unreadable stored result must not discard an otherwise valid receipt.
	group, err := t.lookupGroup(ctx, request.GetAction().GetGroup())
	if err != nil {
		t.logger.WarnContext(ctx, "could not identify the Action result format", "request_id", request.GetId(), "error", err)
		return nil
	}
	if group.GetExecutorKind() != pb.ExecutorKind_EXECUTOR_KIND_MCP {
		return nil
	}
	result, err := actionresult.Result(request, group.GetExecutorKind(), "")
	if err != nil {
		t.logger.WarnContext(ctx, "could not relay the Action's MCP result", "request_id", request.GetId(), "error", err)
		return nil
	}
	return result
}
