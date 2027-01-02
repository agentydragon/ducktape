package codesupervisor

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemetrics"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func workerStart(cell *codestore.Cell) *codemodepb.CommandsResponse {
	return &codemodepb.CommandsResponse{Command: &codemodepb.CommandsResponse_Start{Start: &codemodepb.WorkerStart{
		Source: cell.Start.GetSource(), ToolsJson: cell.Tools, SessionId: cell.SessionID,
		HeapBytes: cell.Start.GetLimits().GetHeapBytes(), ExternalBytes: cell.Start.GetLimits().GetExternalBytes(),
	}}}
}

func workerStartFits(cell *codestore.Cell, max int32) bool {
	limits := cell.Start.GetLimits()
	value, result := limits.GetStoreValueBytes(), limits.GetCallResultBytes()
	// Reject before converting to int. LoadResponse and CallToolResponse use
	// field 1 and StoreRequest uses field 2; all three tags have the same size.
	// A worker's choice of key is separately subject to the RPC limit.
	return value < uint64(max) && result < uint64(max) &&
		protowire.SizeTag(1)+protowire.SizeBytes(int(value)) <= int(max) &&
		protowire.SizeTag(1)+protowire.SizeBytes(int(result)) <= int(max) &&
		proto.Size(workerStart(cell)) <= int(max)
}

// One inherited connection is the entire service's addressing and access
// boundary. Closing its listener never creates another connection.
type workerListener struct {
	addr   net.Addr
	conn   chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newWorkerListener(conn net.Conn) *workerListener {
	l := &workerListener{addr: conn.LocalAddr(), conn: make(chan net.Conn, 1), closed: make(chan struct{})}
	l.conn <- conn
	return l
}

func (l *workerListener) Accept() (net.Conn, error) {
	select {
	case <-l.closed:
		return nil, net.ErrClosed
	case conn := <-l.conn:
		return conn, nil
	}
}

func (l *workerListener) Close() error {
	l.once.Do(func() {
		close(l.closed)
		select {
		case conn := <-l.conn:
			_ = conn.Close()
		default:
		}
	})
	return nil
}

func (l *workerListener) Addr() net.Addr { return l.addr }

type outputCredit struct {
	done chan struct{}
	err  error // published by closing done
}

type workerRPC struct {
	codemodepb.UnimplementedWorkerServiceServer

	host      *Host
	server    *grpc.Server
	listener  *workerListener
	ctx       context.Context
	cancel    context.CancelCauseFunc
	failOnce  sync.Once
	stop      chan struct{}
	ready     chan struct{}
	completed chan struct{}
	stopOnce  sync.Once

	mu         sync.Mutex
	started    bool
	active     int
	idle       chan struct{} // closes when the last accepted callback returns
	completing bool
	outcome    *codemodepb.Finished
	batch      *OutputBatch
	credit     *outputCredit
	retry      chan struct{} // a batch flush or flush tick
}

func serveWorker(host *Host, conn net.Conn) *workerRPC {
	// Commands must remain open when the supervisor cancels Host callbacks,
	// so the worker can still receive the stop request.
	ctx, cancel := context.WithCancelCause(context.Background())
	r := &workerRPC{
		host: host, ctx: ctx, cancel: cancel, listener: newWorkerListener(conn),
		ready: make(chan struct{}), stop: make(chan struct{}), completed: make(chan struct{}),
		batch: host.NewOutputBatch(), credit: &outputCredit{done: make(chan struct{})}, retry: make(chan struct{}),
	}
	max := int(host.limits.GetMaxWorkerMessageBytes())
	options := append(requestvalidation.ServerOptions(),
		grpc.MaxRecvMsgSize(max), grpc.MaxSendMsgSize(max), grpc.WaitForHandlers(true),
		grpc.MaxConcurrentStreams(uint32(host.limits.GetMaxWorkerPendingRequests())+1),
	)
	r.server = grpc.NewServer(options...)
	codemodepb.RegisterWorkerServiceServer(r.server, r)
	go func() {
		defer r.cancel(nil)
		_ = r.server.Serve(r.listener)
	}()
	go r.flushLoop()
	return r
}

func (r *workerRPC) close() {
	r.cancel(nil)
	_ = r.listener.Close()
	r.server.Stop()
}

func (r *workerRPC) requestStop() { r.stopOnce.Do(func() { close(r.stop) }) }

func (r *workerRPC) Commands(_ *codemodepb.CommandsRequest, stream grpc.ServerStreamingServer[codemodepb.CommandsResponse]) error {
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return status.Error(codes.FailedPrecondition, "worker already started")
	}
	r.started = true
	r.mu.Unlock()
	defer r.cancel(nil)
	if err := stream.Send(workerStart(r.host.cell)); err != nil {
		return err
	}
	close(r.ready)
	select {
	case <-r.stop:
		return stream.Send(&codemodepb.CommandsResponse{Command: &codemodepb.CommandsResponse_Stop{Stop: &codemodepb.WorkerStop{}}})
	case <-r.completed:
		return nil
	case <-r.ctx.Done():
		return r.callbackStatus("worker callbacks stopped")
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
}

func (r *workerRPC) begin() (func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.ctx.Err() != nil || r.host.ctx.Err() != nil:
		return nil, status.Error(codes.Canceled, "worker is stopping")
	case !r.started || r.completing || r.outcome != nil:
		return nil, status.Error(codes.FailedPrecondition, "worker is not running")
	case r.active >= int(r.host.limits.GetMaxWorkerPendingRequests()):
		return nil, status.Error(codes.ResourceExhausted, "worker callback limit exceeded")
	}
	if r.active == 0 {
		r.idle = make(chan struct{})
	}
	r.active++
	return func() {
		r.mu.Lock()
		r.active--
		if r.active == 0 {
			close(r.idle)
		}
		r.mu.Unlock()
	}, nil
}

func (r *workerRPC) Load(ctx context.Context, request *codemodepb.LoadRequest) (*codemodepb.LoadResponse, error) {
	end, err := r.begin()
	if err != nil {
		return nil, err
	}
	defer end()
	value, err := r.host.Load(ctx, request.GetKey())
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		return nil, r.callbackError("load", err)
	}
	return &codemodepb.LoadResponse{ValueJson: value}, nil
}

func (r *workerRPC) Store(_ context.Context, request *codemodepb.StoreRequest) (*codemodepb.StoreResponse, error) {
	end, err := r.begin()
	if err != nil {
		return nil, err
	}
	defer end()
	value := request.GetValueJson()
	if !utf8.Valid(value) || !json.Valid(value) {
		return nil, status.Error(codes.InvalidArgument, "saved value must be UTF-8 JSON")
	}
	if err := r.host.Store(request.GetKey(), value); err != nil {
		if errors.Is(err, codestore.ErrStoreLimit) {
			return nil, status.Error(codes.ResourceExhausted, "saved value exceeds the configured storage limit; filter or paginate before storing. See the Storage limits section in /code_mode/reference.md.")
		}
		return nil, r.callbackError("store", err)
	}
	return &codemodepb.StoreResponse{}, nil
}

func (r *workerRPC) Output(ctx context.Context, request *codemodepb.OutputRequest) (*codemodepb.OutputResponse, error) {
	end, err := r.begin()
	if err != nil {
		return nil, err
	}
	defer end()
	output := request.GetOutput()
	event := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Output{Output: output}}
	if uint64(proto.Size(event)) > r.host.limits.GetMaxEventBytes() || codestore.UnreadOutputBytes(output) > r.host.cell.Start.GetLimits().GetUnreadOutputBytes() {
		return nil, status.Error(codes.ResourceExhausted, "output exceeds the event or unread output limit")
	}
	for {
		r.mu.Lock()
		err := r.batch.QueueOutput(output)
		if errors.Is(err, ErrBatchFull) {
			if err = r.flushLocked(); err == nil {
				err = r.batch.QueueOutput(output)
			}
		}
		credit, retry := r.credit, r.retry
		r.mu.Unlock()
		if err == nil {
			select {
			case <-credit.done:
				if credit.err != nil {
					return nil, r.callbackError("flush_output", credit.err)
				}
				return &codemodepb.OutputResponse{}, nil
			case <-ctx.Done():
				return nil, status.FromContextError(ctx.Err()).Err()
			case <-r.host.Done():
				return nil, status.Error(codes.Canceled, "worker is stopping")
			case <-r.ctx.Done():
				return nil, r.callbackStatus("worker callbacks stopped")
			}
		}
		if !errors.Is(err, codestore.ErrOutputBackpressure) {
			return nil, r.callbackError("queue_output", err)
		}
		if err := r.waitRetry(ctx, retry); err != nil {
			return nil, err
		}
	}
}

func (r *workerRPC) CallTool(ctx context.Context, request *codemodepb.CallToolRequest) (*codemodepb.CallToolResponse, error) {
	end, err := r.begin()
	if err != nil {
		return nil, err
	}
	defer end()
	call := request.GetCall()
	if invoke := call.GetInvokeTool(); invoke != nil {
		value := invoke.GetArgumentsJson()
		if !utf8.Valid(value) || !json.Valid(value) {
			return nil, status.Error(codes.InvalidArgument, "tool arguments must be UTF-8 JSON")
		}
	}
	seq, err := r.control(ctx, &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Call{Call: call}})
	if err != nil {
		return nil, err
	}
	started := time.Now()
	result, err := r.host.WaitCall(ctx, seq)
	if call.GetInvokeTool() != nil {
		outcome := valueOutcome(err)
		var limit codemodepb.LimitReason
		switch result.GetResult().(type) {
		case *codemodepb.CallResult_Error:
			outcome = codemetrics.CallbackToolError
			limit = result.GetLimitReason()
		case *codemodepb.CallResult_OutcomeUnknown:
			outcome = codemetrics.CallbackOutcomeUnknown
		case nil:
			if err == nil {
				outcome = codemetrics.CallbackMissing
			}
		}
		if err == nil && uint64(proto.Size(result)) > r.host.cell.Start.GetLimits().GetCallResultBytes() {
			limit = codemodepb.LimitReason_LIMIT_REASON_CALL_RESULT_BYTES
		}
		if limit == codemodepb.LimitReason_LIMIT_REASON_CALL_RESULT_BYTES {
			codemetrics.ObserveCallbackLimit(ctx, codemetrics.ToolCall, limit, started)
		} else {
			codemetrics.ObserveCallback(ctx, codemetrics.ToolCall, outcome, started, 0)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		return nil, r.callbackError("wait_call_result", err)
	}
	if result.GetResult() == nil {
		return nil, r.callbackError("wait_call_result", errMissingCallResult)
	}
	if uint64(proto.Size(result)) > r.host.cell.Start.GetLimits().GetCallResultBytes() {
		return nil, status.Error(codes.ResourceExhausted, "tool result exceeds the cell's call result limit")
	}
	return &codemodepb.CallToolResponse{Result: result}, nil
}

func (r *workerRPC) YieldOutput(ctx context.Context, _ *codemodepb.YieldOutputRequest) (*codemodepb.YieldOutputResponse, error) {
	end, err := r.begin()
	if err != nil {
		return nil, err
	}
	defer end()
	_, err = r.control(ctx, &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_YieldSignal{YieldSignal: &codemodepb.Yield{}}})
	if err != nil {
		return nil, err
	}
	return &codemodepb.YieldOutputResponse{}, nil
}

func (r *workerRPC) Complete(ctx context.Context, request *codemodepb.CompleteRequest) (*codemodepb.CompleteResponse, error) {
	reason := request.GetLimitReason()
	switch reason {
	case codemodepb.LimitReason_LIMIT_REASON_UNSPECIFIED:
	case codemodepb.LimitReason_LIMIT_REASON_MEMORY:
		if request.GetError() == "" {
			return nil, status.Error(codes.InvalidArgument, "a worker memory limit requires a failed completion")
		}
	default:
		return nil, status.Error(codes.InvalidArgument, "unsupported worker completion limit reason")
	}
	r.mu.Lock()
	if r.ctx.Err() != nil || r.host.ctx.Err() != nil {
		r.mu.Unlock()
		return nil, status.Error(codes.Canceled, "worker is stopping")
	}
	if !r.started || r.completing || r.outcome != nil {
		r.mu.Unlock()
		return nil, status.Error(codes.FailedPrecondition, "worker must complete once")
	}
	r.completing = true
	idle := r.idle
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.completing = false
		r.mu.Unlock()
	}()

	// The worker has discarded unawaited promises. A canceled RPC can
	// still be unwinding its handler when Complete arrives on another stream.
	if idle != nil {
		select {
		case <-idle:
		case <-ctx.Done():
			return nil, status.FromContextError(ctx.Err()).Err()
		case <-r.host.Done():
			return nil, status.Error(codes.Canceled, "worker is stopping")
		case <-r.ctx.Done():
			return nil, r.callbackStatus("worker callbacks stopped")
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil || r.host.ctx.Err() != nil {
		return nil, status.Error(codes.Canceled, "worker is stopping")
	}
	if err := r.flushLocked(); err != nil {
		if errors.Is(err, codestore.ErrOutputBackpressure) {
			return nil, status.Error(codes.ResourceExhausted, "worker output is still blocked")
		}
		return nil, r.callbackError("flush_output", err)
	}
	if request.GetSucceeded() != nil {
		r.outcome = &codemodepb.Finished{Status: codemodepb.Finished_STATUS_SUCCEEDED}
	} else {
		r.outcome = failed(request.GetError())
		r.outcome.LimitReason = reason
	}
	close(r.completed)
	return &codemodepb.CompleteResponse{}, nil
}

func (r *workerRPC) control(ctx context.Context, event *codemodepb.CellEvent) (int64, error) {
	if uint64(proto.Size(event)) > r.host.limits.GetMaxEventBytes() {
		return 0, status.Error(codes.ResourceExhausted, "control event exceeds the event byte limit")
	}
	for {
		r.mu.Lock()
		seq, err := r.batch.BeforeControl(event)
		var callbackErr error
		if err != nil && !errors.Is(err, codestore.ErrOutputBackpressure) {
			callbackErr = r.callbackError("publish_control_event", err)
		}
		r.settleCreditLocked(err)
		retry := r.retry
		r.mu.Unlock()
		switch {
		case err == nil:
			return seq, nil
		case errors.Is(err, codestore.ErrOutputBackpressure):
			if err := r.waitRetry(ctx, retry); err != nil {
				return 0, err
			}
		default:
			return 0, callbackErr
		}
	}
}

func (r *workerRPC) waitRetry(ctx context.Context, retry <-chan struct{}) error {
	select {
	case <-retry:
		return nil
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	case <-r.host.Done():
		return status.Error(codes.Canceled, "worker is stopping")
	case <-r.ctx.Done():
		return r.callbackStatus("worker callbacks stopped")
	}
}

func (r *workerRPC) flushLoop() {
	ticker := time.NewTicker(r.host.FlushInterval())
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			r.mu.Lock()
			err := r.flushLocked()
			close(r.retry)
			r.retry = make(chan struct{})
			r.mu.Unlock()
			if err != nil && !errors.Is(err, codestore.ErrOutputBackpressure) {
				r.cancel(nil)
				return
			}
		case <-r.ctx.Done():
			return
		case <-r.host.Done():
			return
		}
	}
}

func (r *workerRPC) flushLocked() error {
	err := r.batch.Flush()
	if err != nil && !errors.Is(err, codestore.ErrOutputBackpressure) {
		r.callbackError("flush_output", err)
	}
	r.settleCreditLocked(err)
	return err
}

func (r *workerRPC) settleCreditLocked(err error) {
	if errors.Is(err, codestore.ErrOutputBackpressure) {
		return
	}
	r.credit.err = err
	close(r.credit.done)
	r.credit = &outputCredit{done: make(chan struct{})}
}
