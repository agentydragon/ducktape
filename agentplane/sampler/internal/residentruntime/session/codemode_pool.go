package session

import (
	"context"
	"encoding/json"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemodepool"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/promptimage"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

// CodeModePoolReader is independent of the default backend for new cells.
// Existing pool handles must keep working when the default is switched back.
type CodeModePoolReader struct {
	Observer       *codemodepool.Observer
	MaxEventWindow int32
}

func (r *Driver) modelCallUsesPool(ctx context.Context, owner sessionstore.Owner, call protocol.ToolInvocation) (bool, error) {
	if r.settings.PoolOnly() {
		return true, nil
	}
	if r.pool == nil {
		return false, nil
	}
	parsed, err := parseCodeModeCall(call)
	if err != nil {
		return true, nil // Invalid input can be rejected without a host.
	}
	if parsed.Wait != nil {
		return r.store.CodeModeCellExists(ctx, owner, parsed.Wait.CellID)
	}
	return r.settings.GetCodeModeBackend() == samplerconfig.CodeModeBackend_CODE_MODE_BACKEND_POSTGRES_POOL, nil
}

func (r *Driver) invokeCodeMode(ctx context.Context, owner sessionstore.Owner, legacy *CodeMode, intentID string, call protocol.ToolInvocation) (sessionstore.ToolResult, error) {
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
		if r.settings.PoolOnly() {
			return rejectCodeModeInput("wait requires a known live cell_id; process session_id is not accepted"), nil
		}
	} else if r.settings.PoolOnly() || r.settings.GetCodeModeBackend() == samplerconfig.CodeModeBackend_CODE_MODE_BACKEND_POSTGRES_POOL {
		if r.pool != nil {
			legacy = r.pool.tools
		}
		return r.startPoolCell(ctx, owner, legacy, intentID, *parsed.Source)
	}
	if legacy == nil {
		return sessionstore.ToolResult{}, protocol.ErrPrecondition
	}
	prepared, err := legacy.prepareParsedCall(ctx, call.CallID, parsed)
	output, err := legacy.runPrepared(ctx, call.CallID, prepared, err)
	return sessionstore.ToolResult{Output: output}, err
}

// The model intent is already durable. Derive one opaque handle per intent so
// an unknown schedule-commit outcome cannot create another worker.
func poolCellHandle(intentID string) string { return "pg-" + intentID }

func (r *Driver) startPoolCell(ctx context.Context, owner sessionstore.Owner, tools *CodeMode, intentID string, source toolcontract.ExecSource) (sessionstore.ToolResult, error) {
	definitions, err := tools.hostTools()
	if err != nil {
		return sessionstore.ToolResult{}, &execPreparationError{cause: err}
	}
	if definitions == nil {
		definitions = []protocol.CodeToolDefinition{}
	}
	catalog, err := json.Marshal(definitions)
	if err != nil {
		return sessionstore.ToolResult{}, &execPreparationError{cause: err}
	}
	handle := poolCellHandle(intentID)
	if err := r.store.ScheduleCodeModeCell(ctx, owner, handle, intentID, &codemodepb.CellStart{
		Source: source.Code, Limits: r.settings.GetCodeModeCellLimits(),
	}, catalog); err != nil {
		return sessionstore.ToolResult{}, err
	}
	return r.observePoolCell(ctx, owner, toolcontract.WaitArguments{
		CellID: handle, YieldTimeMS: source.YieldTimeMS, MaxTokens: source.MaxOutputTokens,
	})
}

func (r *Driver) observePoolCell(ctx context.Context, owner sessionstore.Owner, args toolcontract.WaitArguments) (sessionstore.ToolResult, error) {
	tool := codemodepool.NewTool(r.poolRead.Observer, owner)
	budgets := r.settings.Tools()
	maxTokens := budgets.CodeModeDefaultOutputTokens
	if args.MaxTokens != nil {
		maxTokens = *args.MaxTokens
	}
	yieldMS := min(args.YieldTimeMS, int(r.settings.CodeModeMaxYieldTime()/time.Millisecond))
	yield, _ := ctx.Value(poolYieldKey{}).(<-chan struct{})
	result, err := tool.Result(ctx, codemodepool.WaitRequest{
		CellID: args.CellID, MaxEvents: r.poolRead.MaxEventWindow,
		Timeout: time.Duration(yieldMS) * time.Millisecond, Yield: yield,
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

func (r *Driver) resumePoolExec(ctx context.Context, owner sessionstore.Owner, intentID string) (bool, error) {
	handle, err := r.store.PendingCodeModeCell(ctx, owner)
	if err != nil || handle == "" {
		return false, err
	}
	conversation, err := r.store.Read(ctx, owner)
	if err != nil {
		return false, err
	}
	calls, err := conversation.Transcript.PendingCalls()
	if err != nil {
		return false, err
	}
	if len(calls) == 0 {
		return false, protocol.ErrPrecondition
	}
	origin, err := r.store.CodeModeOriginCall(ctx, owner, intentID)
	if err != nil {
		return false, err
	}
	if calls[0].CallID != origin {
		return false, protocol.ErrPrecondition
	}
	parsed, err := parseCodeModeCall(calls[0])
	if err != nil || parsed.Source == nil {
		return false, protocol.ErrPrecondition
	}
	result, err := r.observePoolCell(ctx, owner, toolcontract.WaitArguments{
		CellID: handle, YieldTimeMS: parsed.Source.YieldTimeMS, MaxTokens: parsed.Source.MaxOutputTokens,
	})
	if err != nil {
		return false, err
	}
	return true, r.store.FinishRecoveredPoolExec(ctx, owner, intentID, handle, calls[0], result)
}
