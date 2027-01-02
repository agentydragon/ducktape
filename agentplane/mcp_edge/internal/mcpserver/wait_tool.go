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
	Result        any             `json:"result,omitempty"`
}

func (t *tools) addWaitForAction(server *mcp.Server) {
	tool := &mcp.Tool{
		Name:  waitForActionName,
		Title: "Wait for an Action",
		Description: "Read your Action receipt by request ID or by the original idempotency key. " +
			"Use wait_seconds to wait for a decision or a terminal state; zero reads once. " +
			"A timeout returns the latest receipt. When an MCP Action produced a result, its content blocks and error flag are relayed, with any structured result under result. " +
			"Read action_request.state before starting dependent work. This tool does not submit or cancel an Action.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"request_id":      map[string]any{"type": "string", "format": "uuid"},
				"idempotency_key": map[string]any{"type": "string", "minLength": 1},
				"until":           map[string]any{"type": "string", "enum": []string{"decision", "terminal"}, "default": "terminal"},
				"wait_seconds":    map[string]any{"type": "number", "minimum": 0, "maximum": t.maxWaitSeconds, "default": 0},
			},
			"oneOf": []map[string]any{
				{"required": []string{"request_id"}},
				{"required": []string{"idempotency_key"}},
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
	request, err := t.namedReceipt(ctx, namedRequest{
		RequestID: input.RequestID, IdempotencyKey: input.IdempotencyKey,
		Wait: waitOptions{WaitSeconds: input.WaitSeconds, WaitUntil: input.Until},
	})
	if err != nil {
		return nil, err
	}
	if request == nil {
		return nil, errors.New("core answered without an Action receipt")
	}
	receipt, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("encode Action receipt: %w", err)
	}
	reply := waitForActionResult{ActionRequest: receipt}
	var result *mcp.CallToolResult
	if request.GetState() == pb.ActionState_ACTION_STATE_SUCCEEDED && request.GetExecution().GetResult() != nil {
		result = t.relayWaitMCPResult(ctx, request)
	}
	if result == nil {
		return actionresult.StructuredResult(reply)
	}
	reply.Result = result.StructuredContent
	result.StructuredContent = reply
	// The full receipt is in structuredContent. Include its handle and state in the text blocks without
	// repeating the stored result's encoded media there.
	result.Content = append(result.Content, &mcp.TextContent{
		Text: fmt.Sprintf("Action request %s: %s.", request.GetId(), request.GetState()),
	})
	return result, nil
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
	result, err := actionresult.Result(request, group.GetExecutorKind(), t.maxWaitSeconds)
	if err != nil {
		t.logger.WarnContext(ctx, "could not relay the Action's MCP result", "request_id", request.GetId(), "error", err)
		return nil
	}
	return result
}
