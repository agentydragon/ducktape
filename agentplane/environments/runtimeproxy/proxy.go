package runtimeproxy

import (
	"context"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/environmentruntimeclient"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type environmentRuntimeProxy struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	server *Server
}

// incomingRoute is the environment a call names: by EnvironmentUIDMetadataKey when the caller sends it, otherwise
// by the five legacy Sandbox headers, checked as before.
func incomingRoute(md metadata.MD, namespace string) (environmentRoute, error) {
	if uids := md.Get(environmentruntimeclient.EnvironmentUIDMetadataKey); len(uids) > 0 {
		if len(uids) != 1 || uids[0] == "" {
			return environmentRoute{}, status.Errorf(codes.InvalidArgument, "exactly one non-empty %s header is required", environmentruntimeclient.EnvironmentUIDMetadataKey)
		}
		return environmentRoute{uid: uids[0]}, nil
	}
	// CLEANUP(added 2026-12-15): Remove this five-header fallback once #24899 lands; it may land only after every
	//   caller of the Environments proxy runs an image that sends EnvironmentUIDMetadataKey.
	target := &identitypb.EnvironmentTarget{}
	owner := &identitypb.ServiceAccount{}
	for _, field := range []struct {
		key   string
		value *string
	}{
		{environmentruntimeclient.SandboxMetadataKey, &target.Name},
		{environmentruntimeclient.SandboxNamespaceMetadataKey, &target.Namespace},
		{environmentruntimeclient.SandboxUIDMetadataKey, &target.Uid},
		{environmentruntimeclient.SandboxOwnerNamespaceMetadataKey, &owner.Namespace},
		{environmentruntimeclient.SandboxOwnerNameMetadataKey, &owner.Name},
	} {
		values := md.Get(field.key)
		if len(values) != 1 || values[0] == "" {
			return environmentRoute{}, status.Errorf(codes.InvalidArgument, "exactly one non-empty %s header is required", field.key)
		}
		*field.value = values[0]
	}
	return legacyRoute(&identitypb.SandboxDestination{Target: target, Owner: owner}, namespace)
}

// connection is this replica's authenticated Runtime connection for the environment the call names. Server.Methods
// admitted the caller.
func (g *Server) connection(ctx context.Context, writes, allowSuspending bool) (*runtimeConnection, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	route, err := incomingRoute(md, g.config.Namespace)
	if err != nil {
		return nil, err
	}
	expectedIncarnationUIDs := md.Get(environmentruntimeclient.IncarnationUIDMetadataKey)
	if len(expectedIncarnationUIDs) > 1 || len(expectedIncarnationUIDs) == 1 && expectedIncarnationUIDs[0] == "" {
		return nil, status.Errorf(codes.InvalidArgument, "%s header must be non-empty and appear at most once", environmentruntimeclient.IncarnationUIDMetadataKey)
	}
	view, err := g.sandboxes.destination(ctx, route, writes, allowSuspending)
	if err != nil {
		trace.SpanFromContext(ctx).SetAttributes(attribute.String("runtime.proxy.route", "destination_unavailable"))
		return nil, unavailable(err)
	}
	if len(expectedIncarnationUIDs) == 1 && expectedIncarnationUIDs[0] != view.incarnation.UID {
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

func (p *environmentRuntimeProxy) GetStatus(ctx context.Context, request *sessionpb.GetStatusRequest) (*sessionpb.EnvironmentRuntimeStatus, error) {
	connection, err := p.server.connection(ctx, false, false)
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
	connection, err := p.server.connection(ctx, false, true)
	if err != nil {
		return nil, err
	}
	return connection.runtime.Quiesce(ctx, request)
}

func (p *environmentRuntimeProxy) PrepareSuspend(ctx context.Context, request *environmentruntimepb.PrepareSuspendRequest) (*emptypb.Empty, error) {
	connection, err := p.server.connection(ctx, false, true)
	if err != nil {
		return nil, err
	}
	return connection.runtime.PrepareSuspend(ctx, request)
}

func (p *environmentRuntimeProxy) ResumeAdmission(ctx context.Context, request *environmentruntimepb.ResumeAdmissionRequest) (*emptypb.Empty, error) {
	connection, err := p.server.connection(ctx, false, true)
	if err != nil {
		return nil, err
	}
	return connection.runtime.ResumeAdmission(ctx, request)
}

var _ environmentruntimepb.EnvironmentRuntimeServer = (*environmentRuntimeProxy)(nil)
