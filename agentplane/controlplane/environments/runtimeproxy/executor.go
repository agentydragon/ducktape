package runtimeproxy

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type executorServer struct {
	executorpb.UnimplementedExecutorServer
	route          func(context.Context, *executorpb.ExecutionScope, bool) (*runtimeConnection, error)
	timeout        time.Duration
	identityScoped bool
}

// An execution handle never substitutes for admission on a new request.
func (s *executorServer) executionConnection(
	ctx context.Context,
	scope *executorpb.ExecutionScope,
	newSession bool,
) (context.Context, *runtimeConnection, context.CancelFunc, error) {
	if !sessionplacement.ValidExecutor(scope.GetDestination()) || !newSession && scope.GetExpectedIncarnationUid() == "" {
		return nil, nil, nil, status.Error(codes.InvalidArgument, "exact executor and expected incarnation are required")
	}
	if s.identityScoped && scope.GetAttribution() != nil {
		return nil, nil, nil, status.Error(codes.InvalidArgument, "Identity callers must omit execution attribution")
	}
	connection, err := s.route(ctx, scope, newSession)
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

func incarnationChanged(environmentUID, incarnationUID string) error {
	changed, err := status.New(codes.FailedPrecondition, "Sandbox incarnation changed").WithDetails(
		&executorpb.SandboxIncarnationChanged{SandboxUid: environmentUID, IncarnationUid: incarnationUID},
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
		if s.identityScoped {
			if err := auth.RevalidateStream(ctx); err != nil {
				return err
			}
			current, err := s.route(ctx, request.Scope, false)
			if err != nil {
				// OpenSession has already reached Runtime. Don't claim it wasn't dispatched.
				return unavailable(err)
			}
			if current != connection {
				return errSupersededConnection
			}
		}
		if first {
			response = proto.CloneOf(response)
			response.IncarnationUid = connection.podUID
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

func (g *Gateway) executionRoute(_ context.Context, scope *executorpb.ExecutionScope, newSession bool) (*runtimeConnection, error) {
	if scope.GetSessionId() == "" || len(scope.GetSessionId()) > 128 {
		return nil, status.Error(codes.InvalidArgument, "sampler Session ID is required and must be at most 128 bytes")
	}
	target := scope.GetDestination().GetTarget()
	uid := target.GetUid()
	c, err := g.observer.admit(uid, "", !newSession)
	if err != nil {
		return nil, err
	}
	return checkedExecutor(scope, c)
}

// The interceptor resolves the live Identity in PolicyService. Use one fresh row for
// binding and routing so a queued command can't inherit permission from an earlier call.
func (g *Server) identityExecutionRoute(ctx context.Context, scope *executorpb.ExecutionScope, _ bool) (*runtimeConnection, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	var caller auth.Identity
	switch a := admission.(type) {
	case auth.IdentityAdmission:
		caller = a.Caller.Identity
	case auth.DelegatedServiceIdentityAdmission:
		caller = a.EffectiveCaller
	default:
		return nil, status.Error(codes.PermissionDenied, "Executor requires an Identity")
	}
	uid := scope.GetDestination().GetTarget().GetUid()
	record, err := g.environments.record(ctx, uid)
	if err != nil {
		return nil, err
	}
	if binding := record.Spec.Identity; binding == nil || binding.UID == "" || binding.UID != caller.UID {
		return nil, status.Error(codes.PermissionDenied, "Environment is not bound to the caller")
	}
	view, err := g.environments.readyDestination(ctx, record, true, false)
	if err != nil {
		return nil, err
	}
	c, err := g.connections.holder(uid)
	if err != nil {
		return nil, err
	}
	a := record.Status.RuntimeAssignment
	if a == nil || a.Generation <= 0 || a.Admission != environmentapi.RuntimeServing || !c.matches(view.identity, view.incarnation.UID) ||
		a.IncarnationUID != c.podUID || a.AcceptedBootID == "" || a.AcceptedBootID != c.bootID ||
		a.ExpectedPeerURI != c.destination.peerURI || net.JoinHostPort(a.Host, strconv.Itoa(int(a.Port))) != c.destination.target {
		return nil, environmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE)
	}
	scope.Attribution = &executorpb.ExecutionScope_IdentityUid{IdentityUid: caller.UID}
	return checkedExecutor(scope, c)
}

func checkedExecutor(scope *executorpb.ExecutionScope, c *runtimeConnection) (*runtimeConnection, error) {
	target := scope.GetDestination().GetTarget()
	uid := target.GetUid()
	// Check the assignment before revealing a replacement incarnation.
	if c.identity.GetUid() != uid || (target.GetName() != "" && c.identity.GetName() != target.GetName()) {
		return nil, status.Error(codes.InvalidArgument, "executor does not match the Runtime assignment")
	}
	if legacy := target.GetNamespace(); legacy != "" {
		peer, err := workloadid.Parse(c.destination.peerURI)
		if err != nil || peer.Namespace != legacy || peer.Name != target.GetName() {
			return nil, status.Error(codes.InvalidArgument, "legacy executor does not match the Runtime credential")
		}
	}
	if scope.GetExpectedIncarnationUid() != "" && scope.GetExpectedIncarnationUid() != c.podUID {
		return nil, incarnationChanged(uid, c.podUID)
	}
	return c, nil
}
