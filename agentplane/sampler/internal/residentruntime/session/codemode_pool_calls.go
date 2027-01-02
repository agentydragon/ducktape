package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionresult"
	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemetrics"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"google.golang.org/protobuf/proto"
)

func (r *Driver) servePoolCalls(ctx context.Context, tools *CodeMode, sessionID string) error {
	wake, gap, unsubscribe, err := r.poolRead.Observer.SubscribeWithRescan(sessionID)
	if err != nil {
		return err
	}
	defer unsubscribe()

	limits := r.settings.GetCodeModePoolCalls()
	maxInFlight := int(limits.GetMaxInFlight())
	type key struct {
		cellID string
		seq    int64
	}
	type settlement struct {
		key key
		err error
	}
	done := make(chan settlement, maxInFlight)
	inFlight := make(map[key]bool)
	workerCtx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		for range len(inFlight) {
			<-done
		}
	}()
	// A reconnect can lose a notification. Reread the bounded inbox on a rescan.
	rescan := time.NewTicker(limits.GetRescanInterval().AsDuration())
	defer rescan.Stop()
	trigger := codemetrics.CallRescan
	for {
		if len(inFlight) < maxInFlight && workerCtx.Err() == nil {
			calls, err := r.store.UnansweredCodeModeCalls(workerCtx, tools.owner, limits.GetMaxInFlight())
			if err != nil {
				return err
			}
			for _, call := range calls {
				if len(inFlight) == maxInFlight {
					break
				}
				k := key{call.CellID, call.Seq}
				if !inFlight[k] {
					inFlight[k] = true
					codemetrics.CallDispatched(workerCtx, trigger)
					go func() { done <- settlement{k, r.settlePoolCall(workerCtx, tools, call)} }()
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
			trigger = codemetrics.CallNotify
		case <-gap:
			trigger = codemetrics.CallRescan
		case <-rescan.C:
			trigger = codemetrics.CallRescan
		case settled := <-done:
			trigger = codemetrics.CallRescan
			delete(inFlight, settled.key)
			if settled.err != nil {
				return settled.err
			}
		}
	}
}

func (r *Driver) settlePoolCall(ctx context.Context, tools *CodeMode, call sessionstore.PendingCodeModeCall) error {
	maxReply := r.settings.GetCodeModeCellLimits().GetCallResultBytes()
	if call.Call.GetNotify() != nil {
		err := r.store.CommitCodeModeNotification(ctx, tools.owner, call.CellID, call.Seq, maxReply)
		if errors.As(err, new(sessionstore.InterruptPendingError)) {
			return r.store.AnswerCodeModeCall(ctx, tools.owner, call.CellID, call.Seq, poolToolError("Code Mode cell interrupted."), maxReply)
		}
		return err
	}
	dispatch, err := r.store.PrepareCodeModeToolCall(ctx, tools.owner, call.CellID, call.Seq)
	switch {
	case errors.As(err, new(sessionstore.InterruptPendingError)):
		return r.store.AnswerCodeModeCall(ctx, tools.owner, call.CellID, call.Seq, poolToolError("Code Mode cell interrupted."), maxReply)
	case errors.Is(err, protocol.ErrInvalid):
		return r.store.AnswerCodeModeCall(ctx, tools.owner, call.CellID, call.Seq, poolToolError("Invalid Code Mode tool invocation."), maxReply)
	case errors.Is(err, protocol.ErrPrecondition):
		// A worker can finish between the inbox read and claim.
		return r.store.AnswerCodeModeCall(ctx, tools.owner, call.CellID, call.Seq, poolToolError("Code Mode cell is no longer live."), maxReply)
	}
	if err != nil {
		return err
	}
	finish := func(ctx context.Context, evidence *intentrecord.ToolResult, reply *codemodepb.CallResult) error {
		if uint64(proto.Size(reply)) > maxReply {
			reply = poolToolError("Tool result exceeds the Code Mode call byte limit.")
			reply.LimitReason = codemodepb.LimitReason_LIMIT_REASON_CALL_RESULT_BYTES
		}
		return r.store.FinishCodeModeToolCall(ctx, tools.owner, sessionstore.CodeModeToolSettlement{
			CellID: call.CellID, Seq: call.Seq, IntentID: dispatch.IntentID, Evidence: evidence, Reply: reply,
		}, maxReply)
	}
	unknown := func() error {
		message := fmt.Sprintf("Tool outcome unknown. Do not replay. Intent: %s.", dispatch.IntentID)
		return finish(ctx, &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Abandoned{Abandoned: &intentrecord.Abandoned{}}},
			&codemodepb.CallResult{Result: &codemodepb.CallResult_OutcomeUnknown{OutcomeUnknown: message}})
	}
	if !dispatch.Dispatch {
		return tools.recoverPoolTool(ctx, dispatch, finish, unknown)
	}
	binding := *tools
	settling := false
	binding.settleWorkerTool = func(ctx context.Context, _ string, evidence *intentrecord.ToolResult, raw json.RawMessage, rejection string) error {
		settling = true
		if raw != nil {
			return finish(ctx, evidence, &codemodepb.CallResult{Result: &codemodepb.CallResult_ToolResultJson{ToolResultJson: raw}})
		}
		if rejection == "" {
			rejection = evidence.GetError()
		}
		return finish(ctx, evidence, poolToolError(rejection))
	}
	err = binding.runToolIntent(sessionstore.WithNestedCell(ctx, call.CellID), dispatch.IntentID, dispatch.Request)
	if err != nil && !settling && ctx.Err() == nil {
		return unknown()
	}
	return err
}

func (r *CodeMode) runToolIntent(ctx context.Context, intent string, request *intentrecord.ToolRequest) error {
	if request.ToolNamespace != nil || request.GetToolName() == receiptTool {
		return r.invokeAction(ctx, intent, request)
	}
	if r.invokeTool == nil {
		const message = "this tool requires an attached environment"
		return r.settleWorkerTool(ctx, intent, toolError(message), nil, message)
	}
	result, err := r.invokeTool(ctx, request.GetToolName(), request.GetInput())
	var rejected *toolcontract.Rejection
	if errors.As(err, &rejected) {
		evidence := toolError(rejected.Message)
		var outcome *executor.ToolOutcomeError
		if errors.As(err, &outcome) {
			evidence = &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_ExecutionFailure{ExecutionFailure: outcome.Evidence()}}
		}
		return r.settleWorkerTool(ctx, intent, evidence, nil, rejected.Message)
	}
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}
	evidence := &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Output{Output: encoded}}
	if viewed, ok := result.(*executor.ViewImageResult); ok {
		evidence.Outcome = &intentrecord.ToolResult_ViewedImage{ViewedImage: viewed.Evidence()}
	}
	return r.settleWorkerTool(ctx, intent, evidence, encoded, "")
}

func toolError(message string) *intentrecord.ToolResult {
	return &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Error{Error: message}}
}

func poolToolError(message string) *codemodepb.CallResult {
	return &codemodepb.CallResult{Result: &codemodepb.CallResult_Error{Error: message}}
}

// A fenced tool is never dispatched again. Recover an Action receipt by its
// original submission key; if there is no evidence of the outcome, say so.
func (r *CodeMode) recoverPoolTool(ctx context.Context, dispatch sessionstore.CodeModeToolDispatch,
	finish func(context.Context, *intentrecord.ToolResult, *codemodepb.CallResult) error, unknown func() error,
) error {
	namespace := dispatch.Request.ToolNamespace
	if namespace == nil || r.actions == nil {
		return unknown()
	}
	kind := r.actions.Catalog().Groups[*namespace].GetExecutorKind()
	if kind == 0 {
		return unknown()
	}
	receipt, err := r.actions.Recover(ctx, dispatch.IntentID)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return unknown()
	}
	if receipt.GetAction().GetGroup() != *namespace || receipt.GetAction().GetName() != dispatch.Request.GetToolName() {
		return unknown()
	}
	receipt, err = r.actions.Await(ctx, receipt.GetId())
	if err != nil {
		return err
	}
	result, err := actionresult.Result(receipt, kind, "")
	if err != nil {
		return unknown()
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return finish(ctx, &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Output{Output: encoded}},
		&codemodepb.CallResult{Result: &codemodepb.CallResult_ToolResultJson{ToolResultJson: encoded}})
}
