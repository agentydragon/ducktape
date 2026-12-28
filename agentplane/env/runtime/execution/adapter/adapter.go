// Package adapter translates typed Executor RPCs to the local Codex exec-server protocol.
package adapter

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/internal/connectionmetrics"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const maxNativeBytes = 1 << 20

type Config struct {
	SendTimeout, DialTimeout         time.Duration
	NotificationQueueCapacity        int
	MaxOpenConnections               int
	MaxOutstandingCallsPerConnection int

	Context context.Context
	// Admit checks the immutable execution scope before session or call reservation.
	Admit func(context.Context, *executorpb.ExecutionScope) error
	// Acquire requests the controller-owned executor and waits for its ready local endpoint.
	Acquire func(context.Context) (string, error)
}
type Adapter struct {
	connections *connectionmetrics.Metrics
	executorpb.UnimplementedExecutorServer
	config   Config
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	sessions map[string]*connection
	opening  int
	workers  sync.WaitGroup
	closed   bool
}

func New(config Config) (*Adapter, error) {
	if config.Context == nil || config.Admit == nil || config.Acquire == nil {
		return nil, errors.New("execution context, admission and acquisition are required")
	}
	if config.SendTimeout <= 0 || config.DialTimeout <= 0 || config.NotificationQueueCapacity <= 0 {
		return nil, errors.New("Codex send and dial timeouts and notification queue capacity must be positive")
	}
	if config.MaxOpenConnections <= 0 {
		return nil, errors.New("max open connections must be positive")
	}
	if config.MaxOutstandingCallsPerConnection <= 0 {
		return nil, errors.New("max outstanding calls per connection must be positive")
	}
	ctx, cancel := context.WithCancel(config.Context)
	a := &Adapter{config: config, ctx: ctx, cancel: cancel, sessions: map[string]*connection{}}
	connections, err := connectionmetrics.Register("codex", config.MaxOpenConnections, a.activeSlots)
	if err != nil {
		cancel()
		return nil, err
	}
	a.connections = connections
	return a, nil
}

func (a *Adapter) authorize(ctx context.Context, scope *executorpb.ExecutionScope) error {
	if scope == nil || scope.Destination == nil || scope.ExpectedIncarnationUid == "" || (scope.GetSessionId() == "" && scope.GetIdentityUid() == "") {
		return status.Error(codes.InvalidArgument, "execution destination, incarnation and Session are required")
	}
	return a.config.Admit(ctx, scope)
}

func (a *Adapter) activeSlots() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.opening + len(a.sessions)
}

func (a *Adapter) Close() error {
	a.mu.Lock()
	if !a.closed {
		a.closed = true
		a.cancel()
	}
	a.mu.Unlock()
	a.workers.Wait()
	return a.connections.Close()
}

func (a *Adapter) reserveCall(scope *executorpb.ExecutionScope, sid string) (*connection, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.ctx.Err() != nil {
		return nil, status.Error(codes.Unavailable, "execution adapter is stopping")
	}
	c := a.sessions[sid]
	if c == nil {
		return nil, status.Error(codes.FailedPrecondition, "execution session connection is closed")
	}
	if err := c.ctx.Err(); err != nil {
		return nil, status.Error(codes.FailedPrecondition, "execution session connection is closing")
	}
	if !proto.Equal(c.scope, scope) {
		return nil, status.Error(codes.PermissionDenied, "execution session belongs to a different scope")
	}
	select {
	case c.calls <- struct{}{}:
	default:
		return nil, status.Error(codes.ResourceExhausted, "execution session has too many outstanding calls")
	}
	a.workers.Add(1)
	return c, nil
}

// Once accepted, the native call belongs to the open session. A canceled unary RPC
// stops waiting without replaying the call or claiming that its process was stopped.
func (a *Adapter) execute(ctx context.Context, scope *executorpb.ExecutionScope, requestID, sid string, work func(*connection, *[]*executorpb.ExecutionNativeFrame) error) (*executorpb.ExecutionStatus, []*executorpb.ExecutionNativeFrame, error) {
	if requestID == "" || len(requestID) > 256 {
		return nil, nil, invalid("request ID is required and limited to 256 bytes")
	}
	if err := a.authorize(ctx, scope); err != nil {
		return nil, nil, err
	}
	c, err := a.reserveCall(scope, sid)
	if err != nil {
		return nil, nil, err
	}
	type result struct {
		status *executorpb.ExecutionStatus
		frames []*executorpb.ExecutionNativeFrame
	}
	done := make(chan result, 1)
	go func() {
		defer a.workers.Done()
		frames := []*executorpb.ExecutionNativeFrame{}
		outcome := executionOutcome(work(c, &frames))
		<-c.calls
		done <- result{status: outcome, frames: frames}
	}()

	select {
	case result := <-done:
		return result.status, result.frames, nil
	case <-ctx.Done():
		return nil, nil, status.FromContextError(ctx.Err()).Err()
	}
}

func executionOutcome(err error) *executorpb.ExecutionStatus {
	if err == nil {
		return &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_COMPLETED}
	}
	var rejected *executorRejectedError
	if errors.As(err, &rejected) {
		code := int32(rejected.code)
		return &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_REJECTED, Message: rejected.message, UpstreamCode: &code}
	}
	var limited *nativeRequestLimitError
	if errors.As(err, &limited) {
		return &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_REJECTED, Message: limited.Error()}
	}
	var admissionRejected *executionAdmissionRejectedError
	if errors.As(err, &admissionRejected) {
		return &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_REJECTED, Message: admissionRejected.message}
	}
	return &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_UNKNOWN, Message: "The native call outcome is unknown; no automatic retry was attempted: " + err.Error()}
}
func invalid(message string) error { return status.Error(codes.InvalidArgument, message) }
