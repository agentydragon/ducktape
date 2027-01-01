package forwarding

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/processpb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func ExecutorRules(executors auth.Rule) auth.Methods {
	return auth.Methods{
		executorpb.Executor_OpenSession_FullMethodName:      executors,
		executorpb.Executor_StartProcess_FullMethodName:     executors,
		executorpb.Executor_ReadProcess_FullMethodName:      executors,
		executorpb.Executor_WriteProcess_FullMethodName:     executors,
		executorpb.Executor_SignalProcess_FullMethodName:    executors,
		executorpb.Executor_TerminateProcess_FullMethodName: executors,
		executorpb.Executor_GetFileMetadata_FullMethodName:  executors,
		executorpb.Executor_OpenFile_FullMethodName:         executors,
		executorpb.Executor_ReadFile_FullMethodName:         executors,
		executorpb.Executor_CloseFile_FullMethodName:        executors,
	}
}

// RegisterIdentityExecutor installs the controller's Identity-authorized route.
func RegisterIdentityExecutor(server *grpc.Server, route func(context.Context, string, *executorpb.ExecutionScope) (*Connection, error), timeout time.Duration) {
	executor := &executorServer{route: route, timeout: timeout}
	executorpb.RegisterExecutorServer(server, executor)
	processpb.RegisterProcessServiceServer(server, &processServer{executor: executor})
}

type executorServer struct {
	executorpb.UnimplementedExecutorServer
	route   func(context.Context, string, *executorpb.ExecutionScope) (*Connection, error)
	timeout time.Duration
}

// An execution handle never substitutes for admission on a new request.
func (s *executorServer) executionConnection(
	ctx context.Context,
	uid string,
	scope *executorpb.ExecutionScope,
	newSession bool,
) (context.Context, *Connection, context.CancelFunc, error) {
	if scope == nil || !newSession && scope.GetExpectedIncarnationUid() == "" {
		return nil, nil, nil, status.Error(codes.InvalidArgument, "execution scope and expected incarnation are required")
	}
	if scope.GetAttribution() != nil {
		return nil, nil, nil, status.Error(codes.InvalidArgument, "Identity callers must omit execution attribution")
	}
	connection, err := s.resolve(ctx, uid, scope)
	if err != nil {
		return nil, nil, nil, executionEnvironmentStatus(err)
	}
	callCtx, stop := context.WithCancel(ctx)
	go func() {
		select {
		case <-connection.Ended:
			stop()
		case <-callCtx.Done():
		}
	}()
	return callCtx, connection, stop, nil
}

func executionEnvironmentStatus(err error) error {
	var environmentError *executionEnvironmentUnavailableError
	if !errors.As(err, &environmentError) {
		return Unavailable(err)
	}
	base := environmentError.GRPCStatus()
	switch environmentError.state {
	case executorpb.ExecutionEnvironmentFailure_STATE_STARTING,
		executorpb.ExecutionEnvironmentFailure_STATE_NOT_READY,
		executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE:
		base = status.New(base.Code(), "Environment's Executor is not ready yet: "+base.Message()+"; retry shortly; if this persists, read readiness with GetEnvironment")
	}
	withDetail, detailErr := base.WithDetails(&executorpb.ExecutionEnvironmentFailure{
		State: environmentError.state, Outcome: executorpb.ExecutionEnvironmentFailure_OUTCOME_NOT_DISPATCHED,
	})
	if detailErr != nil {
		return detailErr
	}
	return withDetail.Err()
}

func incarnationChanged(environmentUID, incarnationUID string) error {
	changed, err := status.New(codes.FailedPrecondition, "Environment incarnation changed").WithDetails(
		&executorpb.EnvironmentIncarnationChanged{EnvironmentUid: environmentUID, IncarnationUid: incarnationUID},
	)
	if err != nil {
		return err
	}
	return changed.Err()
}

type routedRequest interface {
	proto.Message
	GetScope() *executorpb.ExecutionScope
}

func forwardExecution[Request routedRequest, Response any](
	s *executorServer, ctx context.Context, request Request,
	call func(executorpb.ExecutorClient, context.Context, Request, ...grpc.CallOption) (*Response, error),
) (*Response, error) {
	uid, _, err := ResolveRoute(ctx, request)
	if err != nil {
		return nil, err
	}
	callCtx, connection, stop, err := s.executionConnection(ctx, uid, request.GetScope(), false)
	if err != nil {
		return nil, err
	}
	defer stop()
	return call(executorpb.NewExecutorClient(connection.direct), callCtx, request)
}

// OpenSession is the lifetime of one local Codex WebSocket. The Server streams every
// initialization/notification response unchanged and closes its Runtime stream when the caller
// cancels or this replica's Runtime connection ends.
func (s *executorServer) OpenSession(
	request *executorpb.OpenSessionRequest,
	stream grpc.ServerStreamingServer[executorpb.OpenSessionResponse],
) error {
	if request.GetResumeSessionId() != "" && request.GetScope().GetExpectedIncarnationUid() == "" {
		return status.Error(codes.InvalidArgument, "resuming an execution session requires its expected incarnation")
	}
	uid, _, err := ResolveRoute(stream.Context(), request)
	if err != nil {
		return err
	}
	ctx, connection, stop, err := s.executionConnection(stream.Context(), uid, request.GetScope(), true)
	if err != nil {
		return err
	}
	defer stop()
	request = proto.CloneOf(request)
	request.Scope.ExpectedIncarnationUid = connection.PodUID
	private, err := executorpb.NewExecutorClient(connection.direct).OpenSession(ctx, request)
	if err != nil {
		return err
	}
	first := true
	for {
		response, err := private.Recv()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if err := auth.RevalidateStream(ctx); err != nil {
			return err
		}
		current, err := s.resolve(ctx, uid, request.Scope)
		if err != nil {
			// OpenSession has already reached Runtime. Don't claim it wasn't dispatched.
			return Unavailable(err)
		}
		if current != connection {
			return ErrSuperseded
		}
		if first {
			response = proto.CloneOf(response)
			response.IncarnationUid = connection.PodUID
			first = false
		}
		if err := streaming.SendWithin(ctx, s.timeout, stream.Send, response); err != nil {
			return err
		}
	}
}

func (s *executorServer) StartProcess(ctx context.Context, request *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
	return forwardExecution(s, ctx, request, executorpb.ExecutorClient.StartProcess)
}

func (s *executorServer) ReadProcess(ctx context.Context, request *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
	return forwardExecution(s, ctx, request, executorpb.ExecutorClient.ReadProcess)
}

func (s *executorServer) WriteProcess(ctx context.Context, request *executorpb.WriteProcessRequest) (*executorpb.WriteProcessResponse, error) {
	return forwardExecution(s, ctx, request, executorpb.ExecutorClient.WriteProcess)
}

func (s *executorServer) SignalProcess(ctx context.Context, request *executorpb.SignalProcessRequest) (*executorpb.SignalProcessResponse, error) {
	return forwardExecution(s, ctx, request, executorpb.ExecutorClient.SignalProcess)
}

func (s *executorServer) TerminateProcess(ctx context.Context, request *executorpb.TerminateProcessRequest) (*executorpb.TerminateProcessResponse, error) {
	return forwardExecution(s, ctx, request, executorpb.ExecutorClient.TerminateProcess)
}

func (s *executorServer) GetFileMetadata(ctx context.Context, request *executorpb.GetFileMetadataRequest) (*executorpb.GetFileMetadataResponse, error) {
	return forwardExecution(s, ctx, request, executorpb.ExecutorClient.GetFileMetadata)
}

func (s *executorServer) OpenFile(ctx context.Context, request *executorpb.OpenFileRequest) (*executorpb.OpenFileResponse, error) {
	return forwardExecution(s, ctx, request, executorpb.ExecutorClient.OpenFile)
}

func (s *executorServer) ReadFile(ctx context.Context, request *executorpb.ReadFileRequest) (*executorpb.ReadFileResponse, error) {
	return forwardExecution(s, ctx, request, executorpb.ExecutorClient.ReadFile)
}

func (s *executorServer) CloseFile(ctx context.Context, request *executorpb.CloseFileRequest) (*executorpb.CloseFileResponse, error) {
	return forwardExecution(s, ctx, request, executorpb.ExecutorClient.CloseFile)
}

var _ executorpb.ExecutorServer = (*executorServer)(nil)

// Resolve and recheck the exact target both on admission and on each Identity stream response.
func (s *executorServer) resolve(ctx context.Context, uid string, scope *executorpb.ExecutionScope) (*Connection, error) {
	c, err := s.route(ctx, uid, scope)
	if err != nil {
		return nil, err
	}
	return checkedExecutor(uid, scope, c)
}

func checkedExecutor(uid string, scope *executorpb.ExecutionScope, c *Connection) (*Connection, error) {
	// Check the assignment before revealing a replacement incarnation.
	if c.Identity.GetUid() != uid {
		return nil, status.Error(codes.InvalidArgument, "executor does not match the Runtime assignment")
	}
	if scope.GetExpectedIncarnationUid() != "" && scope.GetExpectedIncarnationUid() != c.PodUID {
		return nil, incarnationChanged(uid, c.PodUID)
	}
	return c, nil
}
