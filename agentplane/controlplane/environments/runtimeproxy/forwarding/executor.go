package forwarding

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// RegisterIdentityExecutor installs the controller's Identity-authorized route.
func RegisterIdentityExecutor(server *grpc.Server, route func(context.Context, *executorpb.ExecutionScope, bool) (*Connection, error), timeout time.Duration) {
	executorpb.RegisterExecutorServer(server, &executorServer{route: route, timeout: timeout, identityScoped: true})
}

type executorServer struct {
	executorpb.UnimplementedExecutorServer
	route          func(context.Context, *executorpb.ExecutionScope, bool) (*Connection, error)
	timeout        time.Duration
	identityScoped bool
}

// An execution handle never substitutes for admission on a new request.
func (s *executorServer) executionConnection(
	ctx context.Context,
	scope *executorpb.ExecutionScope,
	newSession bool,
) (context.Context, *Connection, context.CancelFunc, error) {
	if !sessionplacement.ValidExecutor(scope.GetDestination()) || !newSession && scope.GetExpectedIncarnationUid() == "" {
		return nil, nil, nil, status.Error(codes.InvalidArgument, "exact executor and expected incarnation are required")
	}
	if s.identityScoped && scope.GetAttribution() != nil {
		return nil, nil, nil, status.Error(codes.InvalidArgument, "Identity callers must omit execution attribution")
	}
	connection, err := s.resolve(ctx, scope, newSession)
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
	GetEnvironmentUid() string
	GetScope() *executorpb.ExecutionScope
}

// routedScope routes request by its environment_uid when set. Runtimes still require scope.destination,
// so a set environment_uid fills an absent destination and must match a present one.
// CLEANUP(added 2026-12-31): Stop filling scope.destination once no Environment runs a Runtime that
// requires it (ENVIRONMENT_ROUTE_FIELD step 5 in agentplane/plans/environment_route.md).
func routedScope[Request routedRequest](request Request) (Request, error) {
	uid, scope := request.GetEnvironmentUid(), request.GetScope()
	destination := scope.GetDestination().GetTarget().GetUid()
	switch {
	case uid == "" || uid == destination || scope == nil:
		return request, nil
	case scope.GetDestination() == nil:
		request = proto.CloneOf(request)
		request.GetScope().Destination = &identitypb.EnvironmentDestination{Target: &identitypb.EnvironmentTarget{Uid: uid}}
		return request, nil
	default:
		return request, status.Errorf(codes.InvalidArgument, "environment_uid %q does not match the scope destination %q", uid, destination)
	}
}

func forwardExecution[Request routedRequest, Response any](
	s *executorServer, ctx context.Context, request Request,
	call func(executorpb.ExecutorClient, context.Context, Request, ...grpc.CallOption) (*Response, error),
) (*Response, error) {
	request, err := routedScope(request)
	if err != nil {
		return nil, err
	}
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
	request, err := routedScope(request)
	if err != nil {
		return err
	}
	ctx, connection, stop, err := s.executionConnection(stream.Context(), request.GetScope(), true)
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
		if s.identityScoped {
			if err := auth.RevalidateStream(ctx); err != nil {
				return err
			}
			current, err := s.resolve(ctx, request.Scope, false)
			if err != nil {
				// OpenSession has already reached Runtime. Don't claim it wasn't dispatched.
				return Unavailable(err)
			}
			if current != connection {
				return ErrSuperseded
			}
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

func (g *Gateway) executionRoute(_ context.Context, scope *executorpb.ExecutionScope, newSession bool) (*Connection, error) {
	if scope.GetSessionId() == "" || len(scope.GetSessionId()) > 128 {
		return nil, status.Error(codes.InvalidArgument, "sampler Session ID is required and must be at most 128 bytes")
	}
	return g.observer.admit(scope.GetDestination().GetTarget().GetUid(), "", !newSession)
}

// Resolve and recheck the exact target both on admission and on each Identity stream response.
func (s *executorServer) resolve(ctx context.Context, scope *executorpb.ExecutionScope, newSession bool) (*Connection, error) {
	c, err := s.route(ctx, scope, newSession)
	if err != nil {
		return nil, err
	}
	return checkedExecutor(scope, c)
}

func checkedExecutor(scope *executorpb.ExecutionScope, c *Connection) (*Connection, error) {
	target := scope.GetDestination().GetTarget()
	uid := target.GetUid()
	// Check the assignment before revealing a replacement incarnation.
	if c.Identity.GetUid() != uid {
		return nil, status.Error(codes.InvalidArgument, "executor does not match the Runtime assignment")
	}
	if scope.GetExpectedIncarnationUid() != "" && scope.GetExpectedIncarnationUid() != c.PodUID {
		return nil, incarnationChanged(uid, c.PodUID)
	}
	return c, nil
}
