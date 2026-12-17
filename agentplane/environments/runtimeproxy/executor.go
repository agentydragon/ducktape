package runtimeproxy

import (
	"context"
	"errors"
	"io"

	executorpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/executorpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type executorServer struct {
	executorpb.UnimplementedExecutorServer
	server *Server
}

// Resolve each request through the current Sandbox and this replica's Runtime connection. Server.Methods
// admitted the caller.
func (s *executorServer) executionConnection(
	ctx context.Context,
	scope *executorpb.ExecutionScope,
	newSession bool,
) (context.Context, *runtimeConnection, context.CancelFunc, error) {
	g := s.server
	if scope.GetDestination().GetTarget().GetUid() == "" || !newSession && scope.GetExpectedIncarnationUid() == "" ||
		scope.GetSessionId() == "" || len(scope.GetSessionId()) > 128 {
		return nil, nil, nil, status.Error(codes.InvalidArgument, "destination UID, expected incarnation and Session ID are required")
	}
	connection, err := g.executionRoute(ctx, scope, newSession)
	if err != nil {
		return nil, nil, nil, executionEnvironmentStatus(err)
	}
	callCtx, stop := context.WithCancel(ctx)
	go func() {
		select {
		case <-connection.ended:
			stop()
		case <-callCtx.Done():
		}
	}()
	return callCtx, connection, stop, nil
}

func executionEnvironmentStatus(err error) error {
	var environmentError *executionEnvironmentUnavailableError
	if !errors.As(err, &environmentError) {
		return unavailable(err)
	}
	base := environmentError.GRPCStatus()
	withDetail, detailErr := base.WithDetails(&executorpb.ExecutionEnvironmentFailure{
		State: environmentError.state, Outcome: executorpb.ExecutionEnvironmentFailure_OUTCOME_NOT_DISPATCHED,
	})
	if detailErr != nil {
		return detailErr
	}
	return withDetail.Err()
}

func incarnationChanged(sandboxUID, incarnationUID string) error {
	changed, err := status.New(codes.FailedPrecondition, "Sandbox incarnation changed").WithDetails(
		&executorpb.SandboxIncarnationChanged{SandboxUid: sandboxUID, IncarnationUid: incarnationUID},
	)
	if err != nil {
		return err
	}
	return changed.Err()
}

func forwardExecution[Request interface {
	GetScope() *executorpb.ExecutionScope
}, Response any](
	s *executorServer, ctx context.Context, request Request,
	call func(executorpb.ExecutorClient, context.Context, Request, ...grpc.CallOption) (*Response, error),
) (*Response, error) {
	callCtx, connection, stop, err := s.executionConnection(ctx, request.GetScope(), false)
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
	ctx, connection, stop, err := s.executionConnection(stream.Context(), request.GetScope(), true)
	if err != nil {
		return err
	}
	defer stop()
	request = proto.CloneOf(request)
	request.Scope.ExpectedIncarnationUid = connection.podUID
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
		if first {
			response = proto.CloneOf(response)
			response.IncarnationUid = connection.podUID
			first = false
		}
		if err := streaming.SendWithin(ctx, s.server.config.ControlTiming.LivenessTimeout, stream.Send, response); err != nil {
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

func (g *Server) executionRoute(ctx context.Context, scope *executorpb.ExecutionScope, newSession bool) (*runtimeConnection, error) {
	if g.observer != nil {
		uid := scope.GetDestination().GetTarget().GetUid()
		c, err := g.gatewayConnection(ctx, uid, "", !newSession)
		if err == nil && scope.GetExpectedIncarnationUid() != "" && scope.GetExpectedIncarnationUid() != c.podUID {
			return nil, incarnationChanged(uid, c.podUID)
		}
		return c, err
	}
	resolveCtx, cancel := context.WithTimeout(ctx, g.config.ControlTiming.LivenessTimeout)
	// Only OpenSession is new admission. Existing-session unary operations remain valid through
	// quiescing and are fenced when Runtime drains the held session.
	view, err := g.sandboxes.destination(resolveCtx, scope.GetDestination().GetTarget().GetUid(), newSession, false)
	cancel()
	if err != nil {
		return nil, err
	}
	connection, connectionErr := g.connections.holder(view.identity.Uid)
	verified := connectionErr == nil && g.assignmentAdmits(view, connection, !newSession) && connection.matches(view.identity, view.incarnation.UID)
	if scope.GetExpectedIncarnationUid() != "" && scope.GetExpectedIncarnationUid() != view.incarnation.UID {
		if verified && view.identity.Uid != "" && view.incarnation.UID != "" {
			return nil, incarnationChanged(view.identity.Uid, view.incarnation.UID)
		}
		return nil, status.Error(codes.FailedPrecondition, "Sandbox incarnation changed")
	}
	if !verified {
		return nil, environmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE)
	}
	return connection, nil
}
