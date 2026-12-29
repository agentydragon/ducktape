package runtimeproxy

import (
	"context"
	"net"
	"strconv"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeproxy/forwarding"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The interceptor resolves the live Identity in PolicyService. Use one fresh row for
// binding and routing so a queued command can't inherit permission from an earlier call.
func (g *Server) identityExecutionRoute(ctx context.Context, scope *executorpb.ExecutionScope, _ bool) (*forwarding.Connection, error) {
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
	if a == nil || a.Generation <= 0 || a.Admission != environmentapi.RuntimeServing || !c.Matches(view.identity, view.incarnation.UID) ||
		a.IncarnationUID != c.PodUID || a.AcceptedBootID == "" || a.AcceptedBootID != c.BootID ||
		a.ExpectedPeerURI != c.Destination.PeerURI || net.JoinHostPort(a.Host, strconv.Itoa(int(a.Port))) != c.Destination.Target {
		return nil, forwarding.EnvironmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE)
	}
	scope.Attribution = &executorpb.ExecutionScope_IdentityUid{IdentityUid: caller.UID}
	return c, nil
}
