package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"

	"github.com/agentydragon/ducktape/agentplane/env/jsonrpc"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/actions"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/promptimage"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/tooloutput"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

type CodeMode struct {
	perCommandEnvironment bool
	budgets               samplersettings.ToolBudgets
	*codemode.Session
	store            *sessionstore.Store
	owner            sessionstore.Owner
	invokeTool       func(context.Context, string, json.RawMessage) (any, error)
	actions          *actions.Session
	settleWorkerTool func(context.Context, string, *intentrecord.ToolResult, json.RawMessage, string) error
}

func (r *CodeMode) Execute(ctx context.Context, call protocol.ToolInvocation) ([]protocol.ContentPart, error) {
	prepared, err := r.prepareCall(ctx, call)
	return r.runPrepared(ctx, call.CallID, prepared, err)
}

func (r *CodeMode) runPrepared(ctx context.Context, callID string, prepared preparedCall, err error) ([]protocol.ContentPart, error) {
	if err != nil {
		// Codex's FunctionCallError::RespondToModel returns input errors to the model;
		// they do not stop the turn or abandon unrelated live cells and processes.
		var inputError *toolcontract.Rejection
		if errors.As(err, &inputError) {
			return []protocol.ContentPart{{Type: "input_text", Text: "Error: " + inputError.Error()}}, nil
		}
		return nil, err
	}
	return r.executePrepared(ctx, callID, prepared)
}

func (r *CodeMode) executePrepared(ctx context.Context, callID string, prepared preparedCall) ([]protocol.ContentPart, error) {
	ctx = sessionstore.WithCellCall(ctx, callID, prepared.execute)
	started := time.Now()
	value, err := r.Request(ctx, prepared.operation, prepared.execute)
	if err != nil {
		return nil, err
	}
	samplermetrics.ResultReady(ctx)
	var observation tooloutput.Observation
	if !prepared.execute {
		observation, err = tooloutput.DecodeWaitObservation(value)
	} else {
		err = jsonrpc.UnmarshalObject(value, &observation)
	}
	if err != nil {
		return nil, err
	}
	if err := r.observe(ctx, observation); err != nil {
		return nil, err
	}
	wallTime := time.Since(started)
	if duration := observation.Cell.CodeModeHostDurationNS; duration != nil {
		wallTime = time.Duration(*duration)
	}
	maxTokens := r.budgets.CodeModeDefaultOutputTokens
	if prepared.maxTokens != nil {
		maxTokens = *prepared.maxTokens
	}
	output, err := tooloutput.RenderCellOutput(observation, r.CellHandle(observation.Cell.CellID), maxTokens, wallTime)
	if err != nil {
		return nil, err
	}
	// Upstream prepares images when the truncated output enters history.
	return promptimage.PrepareOutputImages(r.budgets.PromptImageInputBytes, output)
}

type preparedCall struct {
	operation codemode.Operation
	execute   bool
	// maxTokens is the model's output token budget; nil uses the configured default.
	maxTokens *int
}

// Parse once so either backend sees the same model-facing tool contract.
func parseCodeModeCall(call protocol.ToolInvocation) (toolcontract.JSONExecRequest, error) {
	switch {
	case call.Name == "exec" && call.Encoding == protocol.ExecEncodingJSON:
		return toolcontract.ParseJSONExecInput(call.Input)
	case call.Name == "wait" && call.Encoding == protocol.ExecEncodingJSON:
		wait, err := toolcontract.ParseWaitArguments(call.Input)
		return toolcontract.JSONExecRequest{Wait: &wait}, err
	case call.Name == "exec" && call.Encoding == protocol.ExecEncodingFreeform:
		source, err := toolcontract.ParseExecSource(call.Input)
		return toolcontract.JSONExecRequest{Source: &source}, err
	default:
		return toolcontract.JSONExecRequest{}, fmt.Errorf("unsupported model tool %q (%s)", call.Name, call.Encoding)
	}
}

func (r *CodeMode) prepareCall(ctx context.Context, call protocol.ToolInvocation) (preparedCall, error) {
	parsed, err := parseCodeModeCall(call)
	if err != nil {
		return preparedCall{}, &toolcontract.Rejection{Message: err.Error()}
	}
	return r.prepareParsedCall(ctx, call.CallID, parsed)
}

func (r *CodeMode) prepareParsedCall(ctx context.Context, callID string, parsed toolcontract.JSONExecRequest) (preparedCall, error) {
	if parsed.Wait != nil {
		return r.prepareWaitArguments(ctx, *parsed.Wait)
	}
	return r.prepareExecute(callID, *parsed.Source)
}

// execPreparationError means session/execute was never sent to the host.
type execPreparationError struct{ cause error }

func (e *execPreparationError) Error() string {
	return "Error: JavaScript was not executed because tool preparation failed: " + e.cause.Error()
}

func (r *CodeMode) prepareExecute(callID string, source toolcontract.ExecSource) (preparedCall, error) {
	hostDefinitions, err := r.hostTools()
	if err != nil {
		return preparedCall{}, &execPreparationError{cause: err}
	}
	definitions, err := json.Marshal(hostDefinitions)
	if err != nil {
		return preparedCall{}, &execPreparationError{cause: err}
	}
	request := codemode.ExecuteRequest{ToolCallID: callID, Source: source.Code, EnabledTools: definitions, YieldTimeMS: source.YieldTimeMS}
	return preparedCall{
		operation: codemode.ExecuteOperation{SessionOperation: codemode.SessionOperation{Method: "session/execute", SessionID: r.ID()}, Request: request},
		execute:   true, maxTokens: source.MaxOutputTokens,
	}, nil
}

func (r *CodeMode) prepareWaitArguments(ctx context.Context, arguments toolcontract.WaitArguments) (preparedCall, error) {
	cellID := arguments.CellID
	state, err := r.store.ExecutionState(ctx, r.owner)
	if err != nil {
		return preparedCall{}, err
	}
	known := false
	for _, cell := range state.Cells {
		if cell.ID == cellID && cell.Status == executionstate.CellLive {
			known = true
			break
		}
	}
	if !known {
		return preparedCall{}, &toolcontract.Rejection{Message: "wait requires a known live cell_id; process session_id is not accepted"}
	}
	nativeID, err := r.NativeCell(cellID)
	if err != nil {
		return preparedCall{}, &toolcontract.Rejection{Message: err.Error()}
	}
	session := codemode.SessionOperation{Method: "session/wait", SessionID: r.ID()}
	if arguments.Terminate {
		session.Method = "session/terminate"
		return preparedCall{operation: codemode.TerminateOperation{SessionOperation: session, CellID: nativeID}, maxTokens: arguments.MaxTokens}, nil
	}
	request := codemode.WaitRequest{CellID: nativeID, YieldTimeMS: arguments.YieldTimeMS}
	return preparedCall{operation: codemode.WaitOperation{SessionOperation: session, Request: request}, maxTokens: arguments.MaxTokens}, nil
}

// observe records the observed cell's lifecycle status.
func (r *CodeMode) observe(ctx context.Context, observation tooloutput.Observation) error {
	status := executionstate.CellCompleted
	switch observation.Kind {
	case tooloutput.ObservationYielded:
		status = executionstate.CellLive
	case tooloutput.ObservationTerminated:
		status = executionstate.CellTerminated
	case tooloutput.ObservationResult:
	default:
		return fmt.Errorf("unsupported cell observation %q", observation.Kind)
	}
	return r.store.CellResult(ctx, r.owner, r.CellHandle(observation.Cell.CellID), status)
}

// Interrupt stops this host's live cells and reports each by cell ID.
func (r *CodeMode) Interrupt(ctx context.Context, timeout time.Duration) (map[string]*intentrecord.CellStop, error) {
	state, err := r.store.ExecutionState(ctx, r.owner)
	if err != nil {
		return nil, err
	}
	outcomes := map[string]*intentrecord.CellStop{}
	failed := func(err error) *intentrecord.CellStop {
		return &intentrecord.CellStop{Outcome: &intentrecord.CellStop_Error{Error: err.Error()}}
	}
	for _, cell := range state.Cells {
		if !strings.HasPrefix(cell.ID, r.ID()+":") || cell.Status != executionstate.CellLive {
			continue
		}
		nativeID, err := r.NativeCell(cell.ID)
		if err != nil {
			outcomes[cell.ID] = failed(err)
			continue
		}
		requestCtx, cancel := context.WithTimeout(ctx, timeout)
		value, requestErr := r.Request(requestCtx, codemode.TerminateOperation{SessionOperation: codemode.SessionOperation{Method: "session/terminate", SessionID: r.ID()}, CellID: nativeID}, false)
		cancel()
		if requestErr != nil {
			outcomes[cell.ID] = failed(requestErr)
			continue
		}
		observation, err := tooloutput.DecodeWaitObservation(value)
		if err != nil {
			outcomes[cell.ID] = failed(err)
			continue
		}
		if err := r.observe(ctx, observation); err != nil {
			outcomes[cell.ID] = failed(err)
		} else {
			outcomes[cell.ID] = &intentrecord.CellStop{Outcome: &intentrecord.CellStop_Stopped{Stopped: observation.Kind != tooloutput.ObservationYielded}}
		}
	}
	return outcomes, nil
}
