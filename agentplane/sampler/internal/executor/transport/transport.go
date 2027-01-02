package transport

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/outputbuffer"
	"google.golang.org/grpc"
)

type Method string

const (
	MethodInitialize       Method = "initialize"
	MethodProcessStart     Method = "process/start"
	MethodProcessRead      Method = "process/read"
	MethodProcessWrite     Method = "process/write"
	MethodProcessSignal    Method = "process/signal"
	MethodProcessTerminate Method = "process/terminate"
	MethodFSGetMetadata    Method = "fs/getMetadata"
	MethodFSOpen           Method = "fs/open"
	MethodFSReadBlock      Method = "fs/readBlock"
	MethodFSClose          Method = "fs/close"
	MethodSessionNotice    Method = "session_notification"
)

type FailureKind string

const (
	FailureTransport           FailureKind = "transport"
	FailureEnvironment         FailureKind = "environment"
	FailureScopeUnavailable    FailureKind = "scope_unavailable"
	FailureIncarnationFence    FailureKind = "incarnation_fence"
	FailureNotDispatched       FailureKind = "not_dispatched"
	FailureRejected            FailureKind = "rejected"
	FailureIncarnationReplaced FailureKind = "incarnation_replaced"
	FailureSessionReplaced     FailureKind = "session_replaced"
)

type Operation[T any] struct {
	Outcome            executorintent.Outcome
	IntentID           string
	ExecutionSessionID string
	Value              T
	Failure            *Failure
}

type Failure struct {
	Kind                  FailureKind
	Method                Method
	Phase                 string
	IntentID              string
	ProcessID             string
	ExecutionSessionID    string
	AfterSequence         *uint64
	RemoteOutcome         executorintent.Outcome
	RequestOutcome        *executorintent.Outcome
	AutomaticReplay       bool
	EnvironmentState      executorpb.ExecutionEnvironmentFailure_State
	CurrentIncarnationUID string
	TransportError        string
	Output                *outputbuffer.Buffer
	Cause                 error
	Recorded              bool
	RejectionCode         int
	RejectionMessage      string
}

func notDispatchedGuidance(method Method) string {
	switch method {
	case MethodProcessStart:
		return "This command did not start. You can submit it again once connected."
	case MethodProcessRead:
		return "Output unavailable. The read was not dispatched. The command may still be running. Check its effects before running it again."
	default:
		return "This request was not dispatched."
	}
}

func (f *Failure) Error() string {
	switch f.Kind {
	case FailureTransport:
		operation := processDescription(f.ProcessID)
		if f.IntentID != "" {
			operation = " intent " + f.IntentID + operation
		}
		var guidance string
		switch f.Method {
		case MethodProcessRead:
			guidance = "Output interrupted. The command may still be running. The command was not replayed. Check its effects before running it again."
		case MethodProcessStart:
			guidance = "The command may have started. Check its effects before submitting it again. The start was not replayed."
		case MethodInitialize:
			guidance = "Could not confirm the executor connection."
		default:
			guidance = "The operation's outcome is unknown. Check its effects before retrying. It was not replayed."
		}
		return fmt.Sprintf("%s %s %s failed%s: %v", guidance, f.Method, f.Phase, operation, f.Cause)
	case FailureEnvironment:
		message := fmt.Sprintf("%s Execution environment is %s; %s was not admitted", notDispatchedGuidance(f.Method), f.EnvironmentState, f.Method)
		if f.RemoteOutcome == executorintent.Outcome_OUTCOME_UNKNOWN {
			return message + "; the existing process outcome remains unknown and was not replayed"
		}
		return message + "; the request was not retried"
	case FailureScopeUnavailable:
		return "cannot fence execution because the retained scope has no incarnation or Environment UID"
	case FailureIncarnationFence:
		if f.RemoteOutcome == executorintent.Outcome_OUTCOME_UNKNOWN {
			return fmt.Sprintf("execution incarnation fence rejected %s; the existing process outcome is unknown and was not replayed; current authorized incarnation UID is %s", f.Method, f.CurrentIncarnationUID)
		}
		return fmt.Sprintf("execution incarnation fence rejected %s before dispatch; current authorized incarnation UID is %s", f.Method, f.CurrentIncarnationUID)
	case FailureNotDispatched:
		return fmt.Sprintf("%s No previous command was replayed. Could not connect for %s%s: %v", notDispatchedGuidance(f.Method), f.Method, processDescription(f.ProcessID), f.Cause)
	case FailureRejected:
		return fmt.Sprintf("exec-server rejected %s (%d): %s", f.Method, f.RejectionCode, f.RejectionMessage)
	case FailureIncarnationReplaced:
		return "execution Environment changed incarnation; old execution handles were abandoned and a fresh session was opened. The requested operation was not dispatched"
	case FailureSessionReplaced:
		return fmt.Sprintf("retained exec-server session %q was definitively lost; its process handles were abandoned and a fresh session was opened. The requested operation was not dispatched and must not be retried automatically", f.ExecutionSessionID)
	}
	if f.Cause != nil {
		return f.Cause.Error()
	}
	return "executor operation failed"
}

func (f *Failure) Unwrap() error { return f.Cause }

type Journal interface {
	BeginExecutorIntent(context.Context, *executorintent.Request) (string, error)
	FinishExecutorIntent(context.Context, string, *executorintent.Result) error
	RecordExecutorNativeFrame(context.Context, NativeFrame) error
}

type NativeFrame struct {
	OperationID         string
	ExecutionSession    string
	Direction           string
	Payload             []byte
	PayloadDigestSHA256 string
	PayloadBytes        int
	OmitPayload         bool
}

type Bindings interface {
	CurrentSession(context.Context) (string, bool, error)
	BindInitialSession(context.Context, string, string, string, *string) error
	BindSession(context.Context, string, *string) error
	RetireLostSession(context.Context, string, string) error
	RebindIncarnation(context.Context, string, string, string, string) error
	RebindIncarnationWithSession(context.Context, string, string, string, string, *string) error
}

type ProcessChangeBroadcaster interface {
	SignalProcessChange()
}

type Connection interface {
	Close() error
}

type Shell struct {
	Name string
	Path string
}

type Config struct {
	SamplerSessionID string
	Client           executorpb.ExecutorClient
	Connection       Connection
	Journal          Journal
	Bindings         Bindings
	ProcessChanges   ProcessChangeBroadcaster
	// EnvironmentUID names the Executor's Environment in every request's environment_uid.
	EnvironmentUID       string
	Scope                *executorpb.ExecutionScope
	Lifetime             context.Context
	InitialSessionID     string
	RPCTimeout           time.Duration
	EffectJournalTimeout time.Duration
	CleanupTimeout       time.Duration
	InitializeTimeout    time.Duration
	ReconnectTimeout     time.Duration
}

type Transport struct {
	samplerSessionID string
	client           executorpb.ExecutorClient
	connection       Connection
	journal          Journal
	bindings         Bindings
	processChanges   ProcessChangeBroadcaster

	environmentUID string
	scopeMu        sync.RWMutex
	scope          *executorpb.ExecutionScope
	shell          *Shell
	workspaceRoot  string

	rpcMu                sync.Mutex
	sessionStateMu       sync.Mutex
	reconnectRequired    bool
	lostSessionConfirmed bool
	sessionGeneration    uint64
	sessionError         error
	closing              bool

	rpcTimeout           time.Duration
	effectJournalTimeout time.Duration
	cleanupTimeout       time.Duration
	initializeTimeout    time.Duration
	reconnectTimeout     time.Duration
	lifetime             context.Context
	sessionStream        grpc.ServerStreamingClient[executorpb.OpenSessionResponse]
	sessionCancel        context.CancelFunc
	sessionDone          chan struct{}
	sessionID            string
}

func New(config Config) *Transport {
	initialSessionID := config.InitialSessionID
	if config.EffectJournalTimeout <= 0 {
		config.EffectJournalTimeout = 5 * time.Second
	}
	if config.CleanupTimeout <= 0 {
		config.CleanupTimeout = 5 * time.Second
	}
	return &Transport{
		client: config.Client, connection: config.Connection, journal: config.Journal,
		bindings: config.Bindings, processChanges: config.ProcessChanges,
		samplerSessionID: config.SamplerSessionID, environmentUID: config.EnvironmentUID, scope: config.Scope, lifetime: config.Lifetime, sessionID: initialSessionID,
		reconnectRequired: initialSessionID != "",
		rpcTimeout:        config.RPCTimeout, initializeTimeout: config.InitializeTimeout,
		effectJournalTimeout: config.EffectJournalTimeout,
		cleanupTimeout:       config.CleanupTimeout,
		reconnectTimeout:     config.ReconnectTimeout,
	}
}

// WorkspaceRoot is the directory reported by this binding's latest successful open.
func (t *Transport) WorkspaceRoot() string {
	t.rpcMu.Lock()
	defer t.rpcMu.Unlock()
	return t.workspaceRoot
}

func (t *Transport) ShellSnapshot() *Shell {
	t.rpcMu.Lock()
	defer t.rpcMu.Unlock()
	if t.shell == nil {
		return nil
	}
	shell := *t.shell
	return &shell
}

func failureFromError(err error) *Failure {
	failure, _ := err.(*Failure)
	return failure
}

// FindFailure retains error-tree matching across wrapped and joined failures.
// Settlement searches for admission failures before the remote failure that caused them.
func FindFailure(err error, kinds ...FailureKind) *Failure {
	if failure, ok := err.(*Failure); ok {
		for _, kind := range kinds {
			if failure.Kind == kind {
				return failure
			}
		}
	}
	switch wrapped := err.(type) {
	case interface{ Unwrap() []error }:
		for _, cause := range wrapped.Unwrap() {
			if failure := FindFailure(cause, kinds...); failure != nil {
				return failure
			}
		}
	case interface{ Unwrap() error }:
		return FindFailure(wrapped.Unwrap(), kinds...)
	}
	return nil
}

func processDescription(id string) string {
	if id == "" {
		return ""
	}
	return " for process " + id
}

func (e *Transport) SamplerSessionID() string { return e.samplerSessionID }
