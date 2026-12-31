package transport

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/outputbuffer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// callTyped journals request, dispatches it and settles its intent. The transport fills request's scope, execution
// session and request ID.
func callTyped[T executionResponse](e *Transport, ctx context.Context, method Method, request proto.Message, read ReadOptions) (Operation[T], error) {
	e.rpcMu.Lock()
	defer e.rpcMu.Unlock()
	var operation Operation[T]
	processID := executorProcessID(request)
	var afterSeq *uint64
	readRequest, isRead := request.(*executorpb.ReadProcessRequest)
	if isRead {
		afterSeq = readRequest.AfterSeq
	}
	if err := e.ensureSessionLocked(ctx, method, processID); err != nil {
		failure := failureFromError(err)
		if failure == nil {
			return operation, err
		}
		return failureOperation[T](failure), nil
	}
	if e.rpcTimeout > 0 {
		var cancel context.CancelFunc
		timeout := e.rpcTimeout
		if isRead {
			timeout = e.ReadBudget(timeout)
		}
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	journaled, setRequestID := intentRequest(request, executionScopeFromContext(ctx, e.ScopeSnapshot()), e.sessionID)
	intent, err := e.journal.BeginExecutorIntent(ctx, journaled)
	if err != nil {
		return operation, err
	}
	setRequestID(intent)
	response, err := e.call(ctx, method, request, read.AttemptTimeout)
	readRetried := false
	if err != nil {
		remoteOutcome := executorintent.Outcome_OUTCOME_NOT_DISPATCHED
		if isRead {
			// The read did not reach the current execution incarnation, but the process
			// may still be running from an earlier successful StartProcess.
			remoteOutcome = executorintent.Outcome_OUTCOME_UNKNOWN
		}
		scope := executionScopeFromContext(ctx, e.ScopeSnapshot())
		if fence := e.incarnationFenceError(err, scope, method, intent, processID, e.sessionID, nil, nil, remoteOutcome); fence != nil {
			if isRead {
				fence.AfterSequence, fence.Output = afterSeq, read.ObservedOutput
			}
			e.setReconnectRequired(true)
			if finishErr := e.finishNested(ctx, intent, fence.result()); finishErr != nil {
				return operation, fmt.Errorf("record stale execution incarnation for %s after %v: %w", method, fence, finishErr)
			}
			fence.Recorded = true
			return failureOperation[T](fence), nil
		}
	}
	var transport *Failure
	if err != nil {
		transport = failureFromError(err)
	}
	if transport != nil {
		if transport.Kind == FailureTransport {
			e.setReconnectRequired(true)
		}
		if transport.Kind == FailureTransport && isRead && ctx.Err() == nil {
			if reconnectErr := e.reconnectLocked(ctx, processID); reconnectErr == nil {
				readRetried = true
				response, err = e.call(ctx, method, request, read.AttemptTimeout)
			} else if !isExecutorConnectionFailure(reconnectErr) {
				finishErr := e.finishNested(ctx, intent, transport.result())
				return operation, fmt.Errorf("resume executor state after %v: %w", transport, errors.Join(reconnectErr, finishErr))
			} else {
				transport.Cause = errors.Join(transport.Cause, fmt.Errorf("resume executor session: %w", reconnectErr))
			}
		}
	}
	if err != nil {
		var failure *Failure
		if failure = failureFromError(err); failure != nil && failure.Kind == FailureEnvironment {
			failure.IntentID = intent
			failure.ProcessID = processID
			failure.ExecutionSessionID = e.sessionID
			if isRead {
				failure.AfterSequence = afterSeq
				failure.Output = read.ObservedOutput
				// A failed read cannot establish whether the already-started process exited.
				failure.RemoteOutcome = executorintent.Outcome_OUTCOME_UNKNOWN
			}
			e.setReconnectRequired(true)
			if finishErr := e.finishNested(ctx, intent, failure.result()); finishErr != nil {
				return operation, fmt.Errorf("record known typed execution %s refusal after %v: %w", method, failure, finishErr)
			}
			failure.Recorded = true
			return failureOperation[T](failure), nil
		}
		if transport = failureFromError(err); transport != nil && transport.Kind == FailureTransport {
			transport.IntentID, transport.ProcessID = intent, processID
			transport.ExecutionSessionID = e.retainedSessionID(ctx)
			e.setReconnectRequired(true)
			if finishErr := e.finishNested(ctx, intent, transport.result()); finishErr != nil {
				return operation, fmt.Errorf("record unknown typed execution %s outcome after %v: %w", method, transport, finishErr)
			}
			transport.Recorded = true
			return failureOperation[T](transport), nil
		}
		if failure = failureFromError(err); failure != nil {
			return failureOperation[T](failure), nil
		}
		return operation, err
	}
	statusValue, frameJournalErr := e.recordResponse(ctx, intent, method, response)
	if statusValue.Outcome == executorpb.ExecutionStatus_OUTCOME_UNKNOWN && isRead && !readRetried && ctx.Err() == nil && frameJournalErr == nil {
		e.setReconnectRequired(true)
		if reconnectErr := e.reconnectLocked(ctx, processID); reconnectErr == nil {
			response, err = e.call(ctx, method, request, read.AttemptTimeout)
			if err == nil {
				statusValue, frameJournalErr = e.recordResponse(ctx, intent, method, response)
			} else {
				statusValue.Message = errors.Join(errors.New(statusValue.Message), err).Error()
			}
		} else if !isExecutorConnectionFailure(reconnectErr) {
			transport := &Failure{Kind: FailureTransport, Method: method, Phase: "native", IntentID: intent, ProcessID: processID, ExecutionSessionID: e.sessionID, Cause: errors.New(statusValue.Message)}
			finishErr := e.finishNested(ctx, intent, transport.result())
			return operation, fmt.Errorf("resume executor state after %v: %w", transport, errors.Join(reconnectErr, finishErr))
		} else if statusValue.Message == "" {
			statusValue.Message = reconnectErr.Error()
		}
	}
	if statusValue.Outcome == executorpb.ExecutionStatus_OUTCOME_REJECTED {
		message := statusValue.Message
		if message == "" {
			message = "request rejected"
		}
		finishErr := e.finishNested(ctx, intent, &executorintent.Result{
			Outcome: executorintent.Outcome_OUTCOME_REJECTED, ExecutionSessionId: e.sessionID,
			Detail: &executorintent.Result_Rejected{Rejected: statusValue},
		})
		if frameJournalErr != nil {
			return operation, errors.Join(frameJournalErr, finishErr)
		}
		if finishErr != nil {
			return operation, fmt.Errorf("record rejected typed execution %s result: %w", method, finishErr)
		}
		failure := &Failure{
			Kind: FailureRejected, Method: method, RejectionCode: int(statusValue.GetUpstreamCode()), RejectionMessage: message,
			IntentID: intent, ProcessID: processID, ExecutionSessionID: e.sessionID,
			AfterSequence: afterSeq, Recorded: true, RemoteOutcome: executorintent.Outcome_OUTCOME_REJECTED,
			RequestOutcome: new(executorintent.Outcome_OUTCOME_REJECTED),
		}
		return Operation[T]{Outcome: executorintent.Outcome_OUTCOME_REJECTED, IntentID: intent, ExecutionSessionID: e.sessionID, Failure: failure}, nil
	}
	if statusValue.Outcome != executorpb.ExecutionStatus_OUTCOME_COMPLETED {
		message := statusValue.Message
		if message == "" {
			message = "remote execution outcome is unknown; operation was not replayed"
		}
		transport = &Failure{Kind: FailureTransport, Method: method, Phase: "native", IntentID: intent, ProcessID: processID, ExecutionSessionID: e.sessionID, Cause: errors.New(message)}
		if finishErr := e.finishNested(ctx, intent, transport.result()); finishErr != nil {
			return operation, fmt.Errorf("record unknown typed execution outcome after %v: %w", transport, errors.Join(frameJournalErr, finishErr))
		}
		e.setReconnectRequired(true)
		if frameJournalErr != nil {
			return operation, frameJournalErr
		}
		return failureOperation[T](transport), nil
	}
	value, ok := response.(T)
	if !ok {
		return operation, errors.Join(frameJournalErr, fmt.Errorf("unexpected typed execution response %T for %s", response, method))
	}
	if finishErr := e.finishNested(ctx, intent, completedResult(e.sessionID, value)); finishErr != nil {
		return operation, errors.Join(frameJournalErr, fmt.Errorf("record completed typed execution %s result: %w", method, finishErr))
	}
	if frameJournalErr != nil {
		return operation, frameJournalErr
	}
	return Operation[T]{Outcome: executorintent.Outcome_OUTCOME_COMPLETED, IntentID: intent, ExecutionSessionID: e.sessionID, Value: value}, nil
}

func addTimeout(base, extra time.Duration) time.Duration {
	const maxDuration = time.Duration(1<<63 - 1)
	if extra > 0 && base > maxDuration-extra {
		return maxDuration
	}
	return base + extra
}

func (e *Transport) ReadBudget(normal time.Duration) time.Duration {
	if normal <= 0 {
		return normal
	}
	// Leave room for the original read, a retained-session reconnect, and
	// either a retried read or a fresh open after definitive native loss.
	return addTimeout(addTimeout(max(normal, e.rpcTimeout), e.reconnectTimeout), addTimeout(max(e.rpcTimeout, e.initializeTimeout), e.effectJournalTimeout))
}

func (e *Transport) newEnvironmentFailure(method Method, intentID, processID, executionSessionID string, afterSequence *uint64, output *outputbuffer.Buffer, cause error) *Failure {
	detail, ok := executionEnvironmentFailureDetail(cause)
	if !ok {
		return nil
	}
	return &Failure{
		Kind: FailureEnvironment, Method: method, IntentID: intentID, ProcessID: processID,
		ExecutionSessionID: executionSessionID, EnvironmentState: detail.GetState(),
		RemoteOutcome: executorintent.Outcome_OUTCOME_NOT_DISPATCHED, RequestOutcome: new(executorintent.Outcome_OUTCOME_NOT_DISPATCHED),
		AfterSequence: afterSequence, Output: output, TransportError: cause.Error(), Cause: cause,
	}
}

func executionEnvironmentFailureDetail(err error) (*executorpb.ExecutionEnvironmentFailure, bool) {
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.Unavailable && st.Code() != codes.FailedPrecondition {
		return nil, false
	}
	for _, detail := range st.Details() {
		failure, ok := detail.(*executorpb.ExecutionEnvironmentFailure)
		if !ok || failure.GetOutcome() != executorpb.ExecutionEnvironmentFailure_OUTCOME_NOT_DISPATCHED ||
			failure.GetState() == executorpb.ExecutionEnvironmentFailure_STATE_UNSPECIFIED {
			continue
		}
		switch failure.GetState() {
		case executorpb.ExecutionEnvironmentFailure_STATE_SUSPENDED,
			executorpb.ExecutionEnvironmentFailure_STATE_STARTING,
			executorpb.ExecutionEnvironmentFailure_STATE_NOT_READY,
			executorpb.ExecutionEnvironmentFailure_STATE_QUIESCING,
			executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE:
			return failure, true
		}
	}
	return nil, false
}

func isDefinitiveLostExecutorSession(rejected *Failure, expectedSession string) bool {
	if rejected == nil || !rejected.Recorded || rejected.Kind != FailureRejected || rejected.Method != MethodInitialize || rejected.RejectionCode != -32600 || expectedSession == "" {
		return false
	}
	// Codex exec-server's session registry reports an absent retained session as exactly
	// "unknown session id <id>" with JSON-RPC invalid_request (-32600). Keep this classifier
	// exact so unrelated rejections and transport outages never retire a live binding.
	return rejected.RejectionMessage == "unknown session id "+expectedSession
}

func executorProcessID(request proto.Message) string {
	if process, ok := request.(interface{ GetProcessId() string }); ok {
		return process.GetProcessId()
	}
	return ""
}

func (e *Transport) finishNested(ctx context.Context, intent string, result *executorintent.Result) error {
	// Once an outcome is known, give its journal write a bounded window independent
	// of the RPC deadline. FinishExecutorIntent still verifies the Session lease.
	journalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.effectJournalTimeout)
	defer cancel()
	return e.journal.FinishExecutorIntent(journalCtx, intent, result)
}

// intentRequest fills request's scope, execution session and routed Environment UID and wraps it for the journal.
// Its request ID is the journaled intent's ID, which setRequestID fills once the intent is recorded.
func intentRequest(request proto.Message, scope *executorpb.ExecutionScope, sessionID string) (journaled *executorintent.Request, setRequestID func(string)) {
	environmentUID := scope.GetDestination().GetTarget().GetUid()
	switch r := request.(type) {
	case *executorpb.StartProcessRequest:
		r.Scope, r.ExecutionSessionId, r.EnvironmentUid = scope, sessionID, environmentUID
		return &executorintent.Request{Operation: &executorintent.Request_StartProcess{StartProcess: r}}, func(id string) { r.RequestId = id }
	case *executorpb.ReadProcessRequest:
		r.Scope, r.ExecutionSessionId, r.EnvironmentUid = scope, sessionID, environmentUID
		return &executorintent.Request{Operation: &executorintent.Request_ReadProcess{ReadProcess: r}}, func(id string) { r.RequestId = id }
	case *executorpb.WriteProcessRequest:
		r.Scope, r.ExecutionSessionId, r.EnvironmentUid = scope, sessionID, environmentUID
		return &executorintent.Request{Operation: &executorintent.Request_WriteProcess{WriteProcess: r}}, func(id string) { r.RequestId = id }
	case *executorpb.SignalProcessRequest:
		r.Scope, r.ExecutionSessionId, r.EnvironmentUid = scope, sessionID, environmentUID
		return &executorintent.Request{Operation: &executorintent.Request_SignalProcess{SignalProcess: r}}, func(id string) { r.RequestId = id }
	case *executorpb.TerminateProcessRequest:
		r.Scope, r.ExecutionSessionId, r.EnvironmentUid = scope, sessionID, environmentUID
		return &executorintent.Request{Operation: &executorintent.Request_TerminateProcess{TerminateProcess: r}}, func(id string) { r.RequestId = id }
	case *executorpb.GetFileMetadataRequest:
		r.Scope, r.ExecutionSessionId, r.EnvironmentUid = scope, sessionID, environmentUID
		return &executorintent.Request{Operation: &executorintent.Request_GetFileMetadata{GetFileMetadata: r}}, func(id string) { r.RequestId = id }
	case *executorpb.OpenFileRequest:
		r.Scope, r.ExecutionSessionId, r.EnvironmentUid = scope, sessionID, environmentUID
		return &executorintent.Request{Operation: &executorintent.Request_OpenFile{OpenFile: r}}, func(id string) { r.RequestId = id }
	case *executorpb.ReadFileRequest:
		r.Scope, r.ExecutionSessionId, r.EnvironmentUid = scope, sessionID, environmentUID
		return &executorintent.Request{Operation: &executorintent.Request_ReadFile{ReadFile: r}}, func(id string) { r.RequestId = id }
	case *executorpb.CloseFileRequest:
		r.Scope, r.ExecutionSessionId, r.EnvironmentUid = scope, sessionID, environmentUID
		return &executorintent.Request{Operation: &executorintent.Request_CloseFile{CloseFile: r}}, func(id string) { r.RequestId = id }
	default:
		panic(fmt.Sprintf("unsupported typed execution request %T", request))
	}
}

func (e *Transport) call(ctx context.Context, method Method, request proto.Message, pageTimeout time.Duration) (executionResponse, error) {
	var response executionResponse
	var err error
	switch method {
	case MethodProcessStart:
		response, err = e.client.StartProcess(ctx, request.(*executorpb.StartProcessRequest))
	case MethodProcessRead:
		// A resumed read gets a fresh attempt within the original recovery budget.
		timeout := e.rpcTimeout
		if pageTimeout > 0 && (timeout <= 0 || pageTimeout < timeout) {
			timeout = pageTimeout
		}
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		response, err = e.client.ReadProcess(ctx, request.(*executorpb.ReadProcessRequest))
	case MethodProcessWrite:
		response, err = e.client.WriteProcess(ctx, request.(*executorpb.WriteProcessRequest))
	case MethodProcessSignal:
		response, err = e.client.SignalProcess(ctx, request.(*executorpb.SignalProcessRequest))
	case MethodProcessTerminate:
		response, err = e.client.TerminateProcess(ctx, request.(*executorpb.TerminateProcessRequest))
	case MethodFSGetMetadata:
		response, err = e.client.GetFileMetadata(ctx, request.(*executorpb.GetFileMetadataRequest))
	case MethodFSOpen:
		response, err = e.client.OpenFile(ctx, request.(*executorpb.OpenFileRequest))
	case MethodFSReadBlock:
		response, err = e.client.ReadFile(ctx, request.(*executorpb.ReadFileRequest))
	case MethodFSClose:
		response, err = e.client.CloseFile(ctx, request.(*executorpb.CloseFileRequest))
	default:
		return nil, fmt.Errorf("unsupported typed execution method %q", method)
	}
	if err != nil {
		if environment := e.newEnvironmentFailure(method, "", "", "", nil, nil, err); environment != nil {
			return nil, environment
		}
		return nil, &Failure{Kind: FailureTransport, Method: method, Phase: "grpc", Cause: err}
	}
	if response == nil {
		return nil, &Failure{Kind: FailureTransport, Method: method, Phase: "response", Cause: errors.New("typed execution response is empty")}
	}
	return response, nil
}

type executionResponse interface {
	proto.Message
	GetStatus() *executorpb.ExecutionStatus
	GetNativeFrames() []*executorpb.ExecutionNativeFrame
}

func (e *Transport) recordResponse(ctx context.Context, intent string, method Method, response executionResponse) (*executorpb.ExecutionStatus, error) {
	result := response.GetStatus()
	if result == nil {
		result = &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_UNKNOWN, Message: "typed execution response omitted its status"}
	}
	if err := e.recordNativeFrames(ctx, intent, e.sessionID, method, response.GetNativeFrames()); err != nil {
		err = fmt.Errorf("record typed %s native evidence: %w", method, err)
		e.setSessionError(err)
		e.setReconnectRequired(true)
		return result, err
	}
	return result, nil
}

// completedResult records a completed response without its status, which the outcome replaces, its native frames,
// which History holds, or file contents.
func completedResult(sessionID string, response executionResponse) *executorintent.Result {
	result := &executorintent.Result{Outcome: executorintent.Outcome_OUTCOME_COMPLETED, ExecutionSessionId: sessionID}
	switch r := proto.CloneOf(response).(type) {
	case *executorpb.OpenSessionResponse:
		r.Status, r.NativeFrames = nil, nil
		result.Detail = &executorintent.Result_OpenSession{OpenSession: r}
	case *executorpb.StartProcessResponse:
		r.Status, r.NativeFrames = nil, nil
		result.Detail = &executorintent.Result_StartProcess{StartProcess: r}
	case *executorpb.ReadProcessResponse:
		r.Status, r.NativeFrames = nil, nil
		result.Detail = &executorintent.Result_ReadProcess{ReadProcess: r}
	case *executorpb.WriteProcessResponse:
		r.Status, r.NativeFrames = nil, nil
		result.Detail = &executorintent.Result_WriteProcess{WriteProcess: r}
	case *executorpb.SignalProcessResponse:
		r.Status, r.NativeFrames = nil, nil
		result.Detail = &executorintent.Result_SignalProcess{SignalProcess: r}
	case *executorpb.TerminateProcessResponse:
		r.Status, r.NativeFrames = nil, nil
		result.Detail = &executorintent.Result_TerminateProcess{TerminateProcess: r}
	case *executorpb.GetFileMetadataResponse:
		r.Status, r.NativeFrames = nil, nil
		result.Detail = &executorintent.Result_GetFileMetadata{GetFileMetadata: r}
	case *executorpb.OpenFileResponse:
		r.Status, r.NativeFrames = nil, nil
		result.Detail = &executorintent.Result_OpenFile{OpenFile: r}
	case *executorpb.ReadFileResponse:
		digest := sha256.Sum256(r.Data)
		result.Detail = &executorintent.Result_ReadFile{ReadFile: &executorintent.FileBlock{Length: uint64(len(r.Data)), Sha256: digest[:], Eof: r.Eof}}
	case *executorpb.CloseFileResponse:
		r.Status, r.NativeFrames = nil, nil
		result.Detail = &executorintent.Result_CloseFile{CloseFile: r}
	default:
		panic(fmt.Sprintf("unsupported typed execution response %T", response))
	}
	return result
}
