package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/actions"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"google.golang.org/protobuf/encoding/protojson"
)

// CodeModeHost binds sampler ownership and tool execution to the shared host.
type CodeModeHost struct {
	budgets samplersettings.ToolBudgets
	*codemode.Manager
	store   *sessionstore.Store
	actions *actions.Client
	// journalFrames is the journal_code_mode_frames setting.
	journalFrames bool
}

func NewCodeModeHost(manager *codemode.Manager, store *sessionstore.Store, actionClient *actions.Client, journalFrames bool, budgets samplersettings.ToolBudgets) *CodeModeHost {
	return &CodeModeHost{budgets: budgets, Manager: manager, store: store, actions: actionClient, journalFrames: journalFrames}
}

func (m *CodeModeHost) OpenSession(ctx context.Context, conversationID string, owner sessionstore.Owner, executor *executor.Executor) (*CodeMode, error) {
	code, err := m.bindTools(ctx, owner, executor)
	if err != nil {
		return nil, err
	}
	var journal codemode.Journal
	if m.store != nil {
		journal = codeJournal{store: m.store, owner: owner, frames: m.journalFrames}
	}
	session, err := m.Manager.OpenSession(ctx, conversationID, journal, code.delegate)
	if err != nil {
		return nil, err
	}
	code.Session = session
	return code, nil
}

func (m *CodeModeHost) bindTools(ctx context.Context, owner sessionstore.Owner, executor *executor.Executor) (*CodeMode, error) {
	code := &CodeMode{budgets: m.budgets, store: m.store, owner: owner}
	if executor != nil {
		code.invokeTool = executor.Invoke
	}
	if m.actions != nil {
		retained, err := m.store.GetSessionForConversation(ctx, owner)
		if err != nil {
			return nil, err
		}
		identity, err := retained.ExecutionIdentity()
		if err != nil {
			return nil, err
		}
		code.actions, err = m.actions.Bind(retained.ID, identity)
		if err != nil {
			return nil, err
		}
	}
	return code, nil
}

// The lease owner is captured once for this binding. Every journal write retains Store's fencing.
type codeJournal struct {
	store  *sessionstore.Store
	owner  sessionstore.Owner
	frames bool
}

func (j codeJournal) Epoch(ctx context.Context) (int, error) {
	return j.store.CodeSessionEpoch(ctx, j.owner)
}

func (j codeJournal) StampHost(ctx context.Context, instanceID string) error {
	return j.store.StampCodeHostInstance(ctx, j.owner, instanceID)
}

// ProtocolEvent records nothing when frames are off; the host's cells, tools and epochs are journaled elsewhere.
func (j codeJournal) ProtocolEvent(ctx context.Context, operationID string, phase eventpb.ExecutionProgress_Phase, object map[string]any) error {
	if !j.frames {
		return nil
	}
	return j.store.ProtocolEvent(ctx, j.owner, operationID, eventpb.ExecutionProgress_KIND_JAVASCRIPT, phase, object)
}

func (j codeJournal) CellStarted(ctx context.Context, cellID string) error {
	return j.store.CellResult(ctx, j.owner, cellID, executionstate.CellLive)
}

func (r *CodeMode) delegate(ctx context.Context, session *codemode.Session, request codemode.Delegate) (codemode.DelegateResult, codemode.DelegateResult, error) {
	var empty codemode.DelegateResult
	if request.Type == "notification/send" {
		// Acknowledge nonblank notifications only after they are durably queued.
		result := codemode.DelegateResult{Status: "ok", Value: &codemode.ToolResult{Type: "notification/delivered"}}
		if strings.TrimSpace(request.Text) != "" {
			err := r.store.QueueNotification(ctx, r.owner, request.CallID, session.CellHandle(request.CellID), request.Text)
			if errors.Is(err, protocol.ErrPrecondition) {
				result = codemode.DelegateResult{Status: "error", Message: fmt.Sprintf("failed to inject exec notify message for cell %s: no active turn", request.CellID)}
			} else if err != nil {
				return empty, empty, err
			}
		}
		return result, result, nil
	}
	if request.Type != "tool/invoke" {
		return empty, empty, fmt.Errorf("unsupported code-mode delegate type %q", request.Type)
	}
	invocation := request.Invocation
	if invocation.ToolName.Name == "" {
		return empty, empty, errors.New("code-mode tool invocation has no supported tool name")
	}
	// tool/invoke carries the native cell handle. Only notification/send
	// carries the provider call ID in the host protocol.
	if invocation.CellID == "" {
		return empty, empty, errors.New("code-mode tool invocation has no cell ID")
	}
	cellID := session.CellHandle(invocation.CellID)
	ctx = sessionstore.WithNestedCell(ctx, cellID)
	intent, err := r.store.RecordToolIntent(ctx, r.owner, &intentrecord.ToolRequest{
		CellId: string(cellID), RuntimeToolCallId: invocation.RuntimeToolCallID, ToolName: invocation.ToolName.Name,
		ToolNamespace: invocation.ToolName.Namespace, ToolKind: invocation.ToolKind, Input: invocation.Input,
	})
	if err != nil {
		return empty, empty, err
	}
	return r.runToolIntent(ctx, intent, invocation)
}

// finishToolIntent commits the effect's evidence. A pool binding also writes
// the worker's reply in that same transaction.
func (r *CodeMode) finishToolIntent(ctx context.Context, intent string, evidence *intentrecord.ToolResult, reply json.RawMessage) error {
	if r.settleWorkerTool != nil {
		return r.settleWorkerTool(ctx, intent, evidence, reply, "")
	}
	return r.store.FinishToolIntent(ctx, r.owner, intent, evidence)
}

func (r *CodeMode) runToolIntent(ctx context.Context, intent string, invocation codemode.ToolInvocation) (codemode.DelegateResult, codemode.DelegateResult, error) {
	var empty codemode.DelegateResult
	if invocation.ToolName.Namespace != nil || invocation.ToolName.Name == receiptTool {
		return r.invokeAction(ctx, intent, invocation)
	}
	if r.invokeTool == nil {
		reply := codemode.DelegateResult{Status: "error", Message: "this tool requires an attached environment"}
		if err := r.finishToolIntent(ctx, intent, toolError(reply.Message), nil); err != nil {
			return empty, empty, err
		}
		return reply, reply, nil
	}
	result, err := r.invokeTool(ctx, invocation.ToolName.Name, invocation.Input)
	var rejected *toolcontract.Rejection
	if errors.As(err, &rejected) {
		// A known rejection settles the nested intent before rejecting the host promise.
		evidence := toolError(rejected.Message)
		var outcome *executor.ToolOutcomeError
		if errors.As(err, &outcome) {
			evidence = &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_ExecutionFailure{ExecutionFailure: outcome.Evidence()}}
		}
		var finishErr error
		if r.settleWorkerTool != nil {
			finishErr = r.settleWorkerTool(ctx, intent, evidence, nil, rejected.Message)
		} else {
			finishErr = r.finishToolIntent(ctx, intent, evidence, nil)
		}
		if finishErr != nil {
			return empty, empty, finishErr
		}
		reply := codemode.DelegateResult{Status: "error", Message: rejected.Message}
		return reply, reply, nil
	}
	if err != nil {
		return empty, empty, err
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return empty, empty, err
	}
	evidence, stored := encoded, &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Output{Output: encoded}}
	if viewed, ok := result.(*executor.ViewImageResult); ok {
		digest := viewed.Evidence()
		evidence, err = protojson.MarshalOptions{UseProtoNames: true}.Marshal(digest)
		if err != nil {
			return empty, empty, err
		}
		stored = &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_ViewedImage{ViewedImage: digest}}
	}
	if err := r.finishToolIntent(ctx, intent, stored, encoded); err != nil {
		return empty, empty, err
	}
	return codemode.DelegateResult{Status: "ok", Value: &codemode.ToolResult{Type: "tool/result", Result: encoded}}, codemode.DelegateResult{Status: "ok", Value: &codemode.ToolResult{Type: "tool/result", Result: evidence}}, nil
}

func toolError(message string) *intentrecord.ToolResult {
	return &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Error{Error: message}}
}
