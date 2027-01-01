package session

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemodepool"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/promptimage"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// CodeModePoolReader is independent of the default backend for new cells.
// Existing pool handles must keep working when the default is switched back.
type CodeModePoolReader struct {
	Observer       *codemodepool.Observer
	MaxEventWindow int32
}

func (r *Driver) invokeCodeMode(ctx context.Context, owner sessionstore.Owner, legacy *CodeMode, call protocol.ToolInvocation) (sessionstore.ToolResult, error) {
	if r.poolRead == nil {
		output, err := legacy.Execute(ctx, call)
		return sessionstore.ToolResult{Output: output}, err
	}
	parsed, err := parseCodeModeCall(call)
	if err != nil {
		return rejectCodeModeInput(err.Error()), nil
	}
	if parsed.Wait != nil {
		durable, err := r.store.CodeModeCellExists(ctx, owner, parsed.Wait.CellID)
		if err != nil {
			return sessionstore.ToolResult{}, err
		}
		if durable {
			return r.observePoolCell(ctx, owner, *parsed.Wait)
		}
	}
	prepared, err := legacy.prepareParsedCall(ctx, call.CallID, parsed)
	output, err := legacy.runPrepared(ctx, call.CallID, prepared, err)
	return sessionstore.ToolResult{Output: output}, err
}

func (r *Driver) observePoolCell(ctx context.Context, owner sessionstore.Owner, args toolcontract.WaitArguments) (sessionstore.ToolResult, error) {
	tool := codemodepool.NewTool(r.poolRead.Observer, owner)
	budgets := r.settings.Tools()
	maxTokens := budgets.CodeModeDefaultOutputTokens
	if args.MaxTokens != nil {
		maxTokens = *args.MaxTokens
	}
	yieldMS := min(args.YieldTimeMS, int(r.settings.CodeModeMaxYieldTime()/time.Millisecond))
	result, err := tool.Result(ctx, codemodepool.WaitRequest{
		CellID: args.CellID, MaxEvents: r.poolRead.MaxEventWindow,
		Timeout: time.Duration(yieldMS) * time.Millisecond,
	}, args.Terminate, maxTokens)
	if err != nil {
		return sessionstore.ToolResult{}, err
	}
	samplermetrics.ResultReady(ctx)
	result.Output, err = promptimage.PrepareOutputImages(budgets.PromptImageInputBytes, result.Output)
	return result, err
}

func rejectCodeModeInput(message string) sessionstore.ToolResult {
	return sessionstore.ToolResult{Output: []protocol.ContentPart{{Type: "input_text", Text: "Error: " + message}}}
}
