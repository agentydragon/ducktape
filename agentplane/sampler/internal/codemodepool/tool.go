package codemodepool

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemetrics"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/tooloutput"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// Tool binds pool operations to the current Session lease.
type Tool struct {
	observer *Observer
	owner    sessionstore.Owner
}

func NewTool(observer *Observer, owner sessionstore.Owner) *Tool {
	return &Tool{observer: observer, owner: owner}
}

// Result observes an existing cell. Only the caller can advance its cursor,
// by committing the returned ToolResult with the model's tool reply.
func (t *Tool) Result(ctx context.Context, req WaitRequest, terminate bool, maxTokens int) (sessionstore.ToolResult, error) {
	if req.CellID == "" || maxTokens < 0 || req.MaxEvents <= 0 || req.Timeout < 0 {
		return sessionstore.ToolResult{}, protocol.ErrInvalid
	}
	started := time.Now()
	if terminate {
		if err := t.observer.store.CancelCodeModeCell(ctx, t.owner, req.CellID); err != nil {
			return sessionstore.ToolResult{}, err
		}
	}
	window, err := t.observer.Wait(ctx, t.owner, req)
	if err != nil {
		return sessionstore.ToolResult{}, err
	}
	switch {
	case window.Expired:
		codemetrics.ExpiredWait(ctx)
		return statusResult("Script result expired"), nil
	case window.Collected || window.Finished && len(window.Events) == 0:
		return statusResult("Script result already collected"), nil
	}
	output, err := tooloutput.RenderDurableCellOutput(window.Events, req.CellID, maxTokens, time.Since(started))
	if err != nil {
		return sessionstore.ToolResult{}, err
	}
	return sessionstore.ToolResult{Output: output, CodeModeCursor: window.Cursor}, nil
}

func statusResult(text string) sessionstore.ToolResult {
	return sessionstore.ToolResult{Output: []protocol.ContentPart{{Type: "input_text", Text: text}}}
}
