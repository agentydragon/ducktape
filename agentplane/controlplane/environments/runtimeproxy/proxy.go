package runtimeproxy

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentruntimeclient"

	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type environmentRuntimeProxy struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	server *Server
}

type gatewayLifecycle struct {
	environmentruntimepb.UnimplementedGatewayLifecycleServiceServer
	gateway *Gateway
}

func (p *gatewayLifecycle) Quiesce(ctx context.Context, req *environmentruntimepb.GatewayLifecycleServiceQuiesceRequest) (*environmentruntimepb.GatewayLifecycleServiceQuiesceResponse, error) {
	if req.GetEnvironmentUid() == "" || req.AssignmentGeneration == 0 || req.IncarnationUid == "" || req.AcceptedBootId == "" || req.Request == nil {
		return nil, status.Error(codes.InvalidArgument, "Quiesce requires a complete Runtime assignment and request")
	}
	f := req.Fence
	if f.GetEnvironmentUid() != req.EnvironmentUid || f.GetAssignmentGeneration() != req.AssignmentGeneration ||
		f.GetIncarnationUid() != req.IncarnationUid || f.GetAcceptedBootId() != req.AcceptedBootId {
		return nil, status.Error(codes.InvalidArgument, "Quiesce fence does not match route")
	}
	return forwardLifecycle(ctx, p, f, environmentruntimepb.LifecycleFence_OPERATION_QUIESCE, func(ctx context.Context, c environmentruntimepb.EnvironmentRuntimeClient) (*environmentruntimepb.GatewayLifecycleServiceQuiesceResponse, error) {
		response, err := c.Quiesce(ctx, req.Request)
		if err != nil {
			return nil, err
		}
		return &environmentruntimepb.GatewayLifecycleServiceQuiesceResponse{Response: response}, nil
	})
}

func forwardLifecycle[T any](ctx context.Context, p *gatewayLifecycle, f *environmentruntimepb.LifecycleFence, operation environmentruntimepb.LifecycleFence_Operation, call func(context.Context, environmentruntimepb.EnvironmentRuntimeClient) (*T, error)) (*T, error) {
	if f.GetOperation() != operation || f.EnvironmentUid == "" || f.IncarnationUid == "" || f.AcceptedBootId == "" || f.AssignmentGeneration == 0 {
		return nil, status.Error(codes.InvalidArgument, "incomplete lifecycle assignment or wrong operation")
	}
	ctx, cancel := context.WithTimeout(ctx, p.gateway.timeout)
	defer cancel()
	observer := p.gateway.observer
	if err := observer.waitForDrain(ctx, f.EnvironmentUid, f.AssignmentGeneration); err != nil {
		return nil, err
	}
	admit := func() (*runtimeConnection, error) {
		if _, err := p.gateway.Authority.Check(ctx, &environmentruntimepb.LifecycleAuthorityServiceCheckRequest{Fence: f}); err != nil {
			return nil, err
		}
		return observer.admitLifecycle(f)
	}
	connection, err := admit()
	if err != nil {
		return nil, err
	}
	response, err := call(ctx, connection.runtime)
	if err != nil {
		return nil, err
	}
	// Never replay a command or accept a stale receipt after withdrawal or reconnect.
	current, err := admit()
	if err != nil {
		return nil, err
	}
	if current != connection {
		return nil, status.Error(codes.Aborted, "Runtime connection changed during lifecycle call")
	}
	return response, nil
}

// connection is this replica's authenticated Runtime connection for the environment the call names. Server.Methods
// admitted the caller.
func routingHeaders(ctx context.Context) (string, string, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	environmentUIDs := md.Get(environmentruntimeclient.EnvironmentUIDMetadataKey)
	if len(environmentUIDs) != 1 || environmentUIDs[0] == "" {
		return "", "", status.Errorf(codes.InvalidArgument, "exactly one non-empty %s header is required", environmentruntimeclient.EnvironmentUIDMetadataKey)
	}
	expectedIncarnationUIDs := md.Get(environmentruntimeclient.IncarnationUIDMetadataKey)
	if len(expectedIncarnationUIDs) > 1 || len(expectedIncarnationUIDs) == 1 && expectedIncarnationUIDs[0] == "" {
		return "", "", status.Errorf(codes.InvalidArgument, "%s header must be non-empty and appear at most once", environmentruntimeclient.IncarnationUIDMetadataKey)
	}
	var expected string
	if len(expectedIncarnationUIDs) == 1 {
		expected = expectedIncarnationUIDs[0]
	}
	return environmentUIDs[0], expected, nil
}

func (g *Gateway) connection(ctx context.Context) (*runtimeConnection, error) {
	uid, expected, err := routingHeaders(ctx)
	if err != nil {
		return nil, err
	}
	c, err := g.observer.admit(uid, expected, false)
	if err != nil {
		return nil, unavailable(err)
	}
	return c, nil
}

func (g *Server) connection(ctx context.Context, allowSuspending bool) (*runtimeConnection, error) {
	uid, expected, err := routingHeaders(ctx)
	if err != nil {
		return nil, err
	}
	view, err := g.environments.destination(ctx, uid, false, allowSuspending)
	if err != nil {
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("runtime.proxy.route", "destination_unavailable"))
		return nil, unavailable(err)
	}
	if expected != "" && expected != view.incarnation.UID {
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("runtime.proxy.route", "expected_incarnation_mismatch"))
		return nil, status.Error(codes.Aborted, "Sandbox Environment Runtime incarnation changed")
	}
	connection, err := g.connections.holder(view.identity.Uid)
	if err != nil {
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("runtime.proxy.route", "connection_unavailable"))
		return nil, err
	}
	if !connection.matches(view.identity, view.incarnation.UID) {
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("runtime.proxy.route", "incarnation_mismatch"))
		return nil, status.Error(codes.Unavailable, "Environment Runtime connection belongs to another incarnation")
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("runtime.proxy.route", "forwarded"))
	return connection, nil
}

func (p *environmentRuntimeProxy) GetStatus(ctx context.Context, request *sessionpb.GetStatusRequest) (*sessionpb.GetStatusResponse, error) {
	connection, err := p.server.connection(ctx, false)
	if err != nil {
		return nil, err
	}
	snapshot, err := connection.runtime.GetStatus(ctx, request)
	if err != nil {
		return nil, err
	}
	return runtimeDiagnostics(snapshot), nil
}

func (p *environmentRuntimeProxy) Quiesce(ctx context.Context, request *sessionpb.QuiesceRequest) (*sessionpb.QuiesceResponse, error) {
	// The controller may have published Quiescing while this Server still caches the preceding
	// SuspendPending phase. Only this controller-authorized control call can use that phase.
	connection, err := p.server.connection(ctx, true)
	if err != nil {
		return nil, err
	}
	return connection.runtime.Quiesce(ctx, request)
}

var _ environmentruntimepb.EnvironmentRuntimeServer = (*environmentRuntimeProxy)(nil)
