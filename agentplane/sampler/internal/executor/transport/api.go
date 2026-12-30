package transport

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/outputbuffer"
)

// ReadOptions is local read state, kept out of the durable intent.
type ReadOptions struct {
	// AttemptTimeout bounds each read attempt within the read's budget; zero leaves the RPC timeout.
	AttemptTimeout time.Duration
	// ObservedOutput is the process output seen before this read, retained with its failure.
	ObservedOutput *outputbuffer.Buffer
}

func (t *Transport) EnsureSession(ctx context.Context) (Operation[struct{}], error) {
	t.rpcMu.Lock()
	defer t.rpcMu.Unlock()
	if err := t.ensureSessionLocked(ctx, MethodProcessStart, ""); err != nil {
		failure := failureFromError(err)
		if failure == nil {
			return Operation[struct{}]{}, err
		}
		return failureOperation[struct{}](failure), nil
	}
	return Operation[struct{}]{Outcome: executorintent.Outcome_OUTCOME_COMPLETED, ExecutionSessionID: t.sessionID}, nil
}

// The operations below fill each request's scope, execution session and request ID.

func (t *Transport) Start(ctx context.Context, request *executorpb.StartProcessRequest) (Operation[*executorpb.StartProcessResponse], error) {
	return callTyped[*executorpb.StartProcessResponse](t, ctx, MethodProcessStart, request, ReadOptions{})
}

func (t *Transport) Read(ctx context.Context, request *executorpb.ReadProcessRequest, options ReadOptions) (Operation[*executorpb.ReadProcessResponse], error) {
	return callTyped[*executorpb.ReadProcessResponse](t, ctx, MethodProcessRead, request, options)
}

func (t *Transport) Write(ctx context.Context, request *executorpb.WriteProcessRequest) (Operation[*executorpb.WriteProcessResponse], error) {
	return callTyped[*executorpb.WriteProcessResponse](t, ctx, MethodProcessWrite, request, ReadOptions{})
}

func (t *Transport) Signal(ctx context.Context, request *executorpb.SignalProcessRequest) (Operation[*executorpb.SignalProcessResponse], error) {
	return callTyped[*executorpb.SignalProcessResponse](t, ctx, MethodProcessSignal, request, ReadOptions{})
}

func (t *Transport) Terminate(ctx context.Context, request *executorpb.TerminateProcessRequest) (Operation[*executorpb.TerminateProcessResponse], error) {
	return callTyped[*executorpb.TerminateProcessResponse](t, ctx, MethodProcessTerminate, request, ReadOptions{})
}

func (t *Transport) GetMetadata(ctx context.Context, request *executorpb.GetFileMetadataRequest) (Operation[*executorpb.GetFileMetadataResponse], error) {
	return callTyped[*executorpb.GetFileMetadataResponse](t, ctx, MethodFSGetMetadata, request, ReadOptions{})
}

func (t *Transport) OpenFile(ctx context.Context, request *executorpb.OpenFileRequest) (Operation[*executorpb.OpenFileResponse], error) {
	return callTyped[*executorpb.OpenFileResponse](t, ctx, MethodFSOpen, request, ReadOptions{})
}

func (t *Transport) ReadBlock(ctx context.Context, request *executorpb.ReadFileRequest) (Operation[*executorpb.ReadFileResponse], error) {
	return callTyped[*executorpb.ReadFileResponse](t, ctx, MethodFSReadBlock, request, ReadOptions{})
}

func (t *Transport) CloseFile(ctx context.Context, request *executorpb.CloseFileRequest) (Operation[*executorpb.CloseFileResponse], error) {
	return callTyped[*executorpb.CloseFileResponse](t, ctx, MethodFSClose, request, ReadOptions{})
}

func failureOperation[T any](failure *Failure) Operation[T] {
	outcome := executorintent.Outcome_OUTCOME_UNKNOWN
	switch failure.Kind {
	case FailureEnvironment, FailureScopeUnavailable, FailureIncarnationFence, FailureNotDispatched, FailureIncarnationReplaced, FailureSessionReplaced:
		outcome = executorintent.Outcome_OUTCOME_NOT_DISPATCHED
	case FailureRejected:
		outcome = executorintent.Outcome_OUTCOME_REJECTED
	case FailureTransport:
		outcome = executorintent.Outcome_OUTCOME_UNKNOWN
	}
	return Operation[T]{Outcome: outcome, IntentID: failure.IntentID, ExecutionSessionID: failure.ExecutionSessionID, Failure: failure}
}
