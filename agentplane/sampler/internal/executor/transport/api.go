package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/jsonrpc"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/outputbuffer"
)

// Request JSON is the durable executor intent. Keep local read state out of it.
type EnvironmentPolicy struct {
	Inherit               string            `json:"inherit"`
	IgnoreDefaultExcludes bool              `json:"ignoreDefaultExcludes"`
	Exclude               []string          `json:"exclude"`
	Set                   map[string]string `json:"set"`
	IncludeOnly           []string          `json:"includeOnly"`
}

type StartRequest struct {
	ProcessID string             `json:"processId"`
	Argv      []string           `json:"argv"`
	Cwd       string             `json:"cwd"`
	EnvPolicy *EnvironmentPolicy `json:"envPolicy,omitempty"`
	Env       map[string]string  `json:"env"`
	TTY       bool               `json:"tty"`
	PipeStdin bool               `json:"pipeStdin,omitempty"`
	Arg0      *string            `json:"arg0,omitempty"`
}

type Started struct {
	ProcessID string `json:"processId"`
}

type ReadRequest struct {
	ProcessID      string               `json:"processId"`
	AfterSeq       *uint64              `json:"afterSeq"`
	MaxBytes       int                  `json:"maxBytes"`
	WaitMS         int                  `json:"waitMs"`
	AttemptTimeout time.Duration        `json:"-"`
	ObservedOutput *outputbuffer.Buffer `json:"-"`
}

type Chunk struct {
	Seq    uint64 `json:"seq"`
	Stream string `json:"stream"`
	Chunk  []byte `json:"chunk"`
}

type ReadResult struct {
	Chunks   []Chunk `json:"chunks"`
	NextSeq  uint64  `json:"nextSeq"`
	Exited   bool    `json:"exited"`
	ExitCode *int    `json:"exitCode"`
	Closed   bool    `json:"closed"`
	Failure  *string `json:"failure"`
}

type WriteRequest struct {
	ProcessID string `json:"processId"`
	Chunk     []byte `json:"chunk"`
	WriteID   string `json:"writeId"`
}

type WriteResult struct {
	Status string `json:"status"`
}

type SignalRequest struct {
	ProcessID string `json:"processId"`
	Signal    string `json:"signal"`
}

type TerminateRequest struct {
	ProcessID string `json:"processId"`
}

type Terminated struct {
	Running bool `json:"running"`
}

type GetMetadataRequest struct {
	Path string `json:"path"`
}

type Metadata struct {
	IsDirectory bool   `json:"isDirectory"`
	IsFile      bool   `json:"isFile"`
	IsSymlink   bool   `json:"isSymlink"`
	Size        uint64 `json:"size"`
}

type OpenFileRequest struct {
	HandleID string `json:"handleId"`
	Path     string `json:"path"`
	Mode     string `json:"mode"`
}

type OpenedFile struct {
	HandleID string `json:"handleId"`
}

type ReadBlockRequest struct {
	HandleID string `json:"handleId"`
	Offset   uint64 `json:"offset"`
	Len      int    `json:"len"`
}

type Block struct {
	Chunk []byte `json:"chunk"`
	EOF   bool   `json:"eof"`
}

type CloseFileRequest struct {
	HandleID string `json:"handleId"`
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
	return Operation[struct{}]{Outcome: Completed, ExecutionSessionID: t.sessionID}, nil
}

func (t *Transport) Start(ctx context.Context, request StartRequest) (Operation[Started], error) {
	return callTyped[Started](t, ctx, MethodProcessStart, request)
}

func (t *Transport) Read(ctx context.Context, request ReadRequest) (Operation[ReadResult], error) {
	return callTyped[ReadResult](t, ctx, MethodProcessRead, request)
}

func (t *Transport) Write(ctx context.Context, request WriteRequest) (Operation[WriteResult], error) {
	return callTyped[WriteResult](t, ctx, MethodProcessWrite, request)
}

func (t *Transport) Signal(ctx context.Context, request SignalRequest) (Operation[struct{}], error) {
	return callTyped[struct{}](t, ctx, MethodProcessSignal, request)
}

func (t *Transport) Terminate(ctx context.Context, request TerminateRequest) (Operation[Terminated], error) {
	return callTyped[Terminated](t, ctx, MethodProcessTerminate, request)
}

func (t *Transport) GetMetadata(ctx context.Context, request GetMetadataRequest) (Operation[Metadata], error) {
	return callTyped[Metadata](t, ctx, MethodFSGetMetadata, request)
}

func (t *Transport) OpenFile(ctx context.Context, request OpenFileRequest) (Operation[OpenedFile], error) {
	return callTyped[OpenedFile](t, ctx, MethodFSOpen, request)
}

func (t *Transport) ReadBlock(ctx context.Context, request ReadBlockRequest) (Operation[Block], error) {
	return callTyped[Block](t, ctx, MethodFSReadBlock, request)
}

func (t *Transport) CloseFile(ctx context.Context, request CloseFileRequest) (Operation[struct{}], error) {
	return callTyped[struct{}](t, ctx, MethodFSClose, request)
}

func callTyped[T any](t *Transport, ctx context.Context, method Method, request any) (Operation[T], error) {
	raw, err := t.rpc(ctx, method, request)
	if err != nil {
		return Operation[T]{}, err
	}
	result := Operation[T]{
		Outcome: raw.Outcome, IntentID: raw.IntentID, ExecutionSessionID: raw.ExecutionSessionID,
		Evidence: raw.Evidence, Failure: raw.Failure,
	}
	if raw.Outcome != Completed {
		return result, nil
	}
	if err := jsonrpc.UnmarshalObject(raw.Value, &result.Value); err != nil {
		return Operation[T]{}, fmt.Errorf("decode typed execution %s result: %w", method, err)
	}
	return result, nil
}

func failureOperation[T any](failure *Failure) Operation[T] {
	outcome := Unknown
	switch failure.Kind {
	case FailureEnvironment, FailureScopeUnavailable, FailureIncarnationFence, FailureNotDispatched, FailureIncarnationReplaced, FailureSessionReplaced:
		outcome = NotDispatched
	case FailureRejected:
		outcome = Rejected
	case FailureTransport:
		outcome = Unknown
	}
	return Operation[T]{
		Outcome: outcome, IntentID: failure.IntentID,
		ExecutionSessionID: failure.ExecutionSessionID, Evidence: failure.Evidence, Failure: failure,
	}
}

func marshalEvidence(evidence any) (json.RawMessage, error) {
	encoded, err := json.Marshal(evidence)
	if err != nil {
		return nil, fmt.Errorf("encode executor operation evidence: %w", err)
	}
	return encoded, nil
}
