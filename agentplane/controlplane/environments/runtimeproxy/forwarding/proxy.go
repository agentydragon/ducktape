package forwarding

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentruntimeclient"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/environmentroute"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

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
	admit := func() (*Connection, error) {
		if _, err := p.gateway.Authority.Check(ctx, &environmentruntimepb.LifecycleAuthorityServiceCheckRequest{Fence: f}); err != nil {
			return nil, err
		}
		return observer.admitLifecycle(f)
	}
	connection, err := admit()
	if err != nil {
		return nil, err
	}
	response, err := call(ctx, connection.Runtime)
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

// ResolveRoute returns the Environment UID a call is for, which is the request field that the method's
// environment_route option names, and the optional incarnation fence from the x-agentplane-incarnation-uid
// header.
func ResolveRoute(ctx context.Context, request proto.Message) (string, string, error) {
	method, _ := grpc.Method(ctx)
	uid, routed, err := environmentroute.EnvironmentUID(method, request)
	if err != nil {
		return "", "", status.Error(codes.Internal, err.Error())
	}
	if !routed {
		return "", "", status.Errorf(codes.Internal, "%s has no environment_route", method)
	}
	if uid == "" {
		return "", "", status.Errorf(codes.InvalidArgument, "%s request names no Environment in its environment_route field", method)
	}
	md, _ := metadata.FromIncomingContext(ctx)
	expectedIncarnationUIDs := md.Get(environmentruntimeclient.IncarnationUIDMetadataKey)
	switch {
	case len(expectedIncarnationUIDs) == 0:
		return uid, "", nil
	case len(expectedIncarnationUIDs) > 1 || expectedIncarnationUIDs[0] == "":
		return "", "", status.Errorf(codes.InvalidArgument, "%s header must be non-empty and appear at most once", environmentruntimeclient.IncarnationUIDMetadataKey)
	default:
		return uid, expectedIncarnationUIDs[0], nil
	}
}

func (g *Gateway) connection(ctx context.Context, request proto.Message) (*Connection, error) {
	uid, expected, err := ResolveRoute(ctx, request)
	if err != nil {
		return nil, err
	}
	c, err := g.observer.admit(uid, expected, false)
	if err != nil {
		return nil, Unavailable(err)
	}
	return c, nil
}
