package runtimeproxy

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeproxy/forwarding"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// RuntimeStatus is Environments' internal diagnostic read on its replica-local transport.
// The caller supplies the incarnation from an uncached Environment read; no incoming proxy headers
// or caller credentials are forwarded to the Runtime.
func (g *Server) RuntimeStatus(ctx context.Context, target *identitypb.EnvironmentTarget, incarnationUID string) (*sessionpb.GetStatusResponse, error) {
	if target.GetNamespace() == "" || target.GetName() == "" || target.GetUid() == "" || incarnationUID == "" {
		return nil, status.Error(codes.InvalidArgument, "exact environment and incarnation are required")
	}
	view, err := g.environments.destination(ctx, target.Uid, false, false)
	if err != nil {
		return nil, forwarding.Unavailable(err)
	}
	if view.incarnation.UID != incarnationUID {
		return nil, status.Error(codes.Aborted, "environment incarnation changed")
	}
	connection, err := g.connections.holder(target.Uid)
	if err != nil {
		return nil, err
	}
	if !connection.Matches(target, incarnationUID) {
		return nil, status.Error(codes.Unavailable, "Runtime connection belongs to another incarnation")
	}
	snapshot, err := connection.Runtime.GetStatus(ctx, &sessionpb.GetStatusRequest{})
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		return nil, status.Error(codes.Unavailable, "Runtime diagnostics read failed")
	}
	if snapshot.GetEnvironmentRuntimeBootId() != connection.BootID || connection.BootID == "" {
		return nil, status.Error(codes.Unavailable, "Runtime diagnostics boot changed")
	}
	current, err := g.connections.holder(target.Uid)
	if err != nil {
		return nil, err
	}
	if current != connection {
		return nil, status.Error(codes.Aborted, "Runtime observation changed")
	}
	return runtimeDiagnostics(snapshot), nil
}

// Select the diagnostic fields explicitly: an older Runtime can still return the removed
// per-Session field as unknown protobuf data, which must not cross the proxy boundary.
func runtimeDiagnostics(snapshot *sessionpb.GetStatusResponse) *sessionpb.GetStatusResponse {
	return &sessionpb.GetStatusResponse{
		Processes:                snapshot.GetProcesses(),
		EnvironmentRuntimeBootId: snapshot.GetEnvironmentRuntimeBootId(),
		Lifecycle:                snapshot.GetLifecycle(),
	}
}

// ResourceSample returns the most recent authenticated observation on this replica.
func (g *Server) ResourceSample(target *identitypb.EnvironmentTarget, incarnationUID string) (*environmentruntimepb.RuntimeResources, string) {
	connection, err := g.connections.holder(target.GetUid())
	if err != nil || !connection.Matches(target, incarnationUID) {
		return nil, ""
	}
	return connection.Resources.Load(), connection.BootID
}
