package runtimeproxy

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeproxy/forwarding"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type environmentRuntimeProxy struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	server *Server
}

func (g *Server) connection(ctx context.Context, allowSuspending bool) (*forwarding.Connection, error) {
	uid, expected, err := forwarding.RoutingHeaders(ctx)
	if err != nil {
		return nil, err
	}
	view, err := g.environments.destination(ctx, uid, false, allowSuspending)
	if err != nil {
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("runtime.proxy.route", "destination_unavailable"))
		return nil, forwarding.Unavailable(err)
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
	if !connection.Matches(view.identity, view.incarnation.UID) {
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
	snapshot, err := connection.Runtime.GetStatus(ctx, request)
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
	return connection.Runtime.Quiesce(ctx, request)
}

var _ environmentruntimepb.EnvironmentRuntimeServer = (*environmentRuntimeProxy)(nil)
