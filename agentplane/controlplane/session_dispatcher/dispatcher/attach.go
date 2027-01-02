package dispatcher

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	journalpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/journalauthorizationpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// JournalAuthorization exposes only a comparison with committed placement.
// A pending destination cannot export until CompleteHandoff publishes it.
type JournalAuthorization struct {
	journalpb.UnimplementedJournalAuthorizationServiceServer
	Store *store.Store
}

func (a JournalAuthorization) CheckJournalExporter(ctx context.Context, req *journalpb.CheckJournalExporterRequest) (*journalpb.CheckJournalExporterResponse, error) {
	if !canonicaluuid.Valid(req.GetSessionId()) || req.GetEnvironmentUid() == "" || req.GetHarnessStoreUid() == "" || req.GetPlacementGeneration() < 1 {
		return nil, status.Error(codes.InvalidArgument, "incomplete native journal placement")
	}
	row, err := a.Store.GetSession(ctx, req.SessionId)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	// Match the retained execution Identity by UID, including after deletion or name reuse.
	match := store.SameIdentity(row.ExecutionIdentity, req.ExecutionIdentity)
	if row.Spec.GetPlacement().GetEnvironmentHosted() == nil || row.EnvironmentDeletedAt != nil || row.EnvironmentUID != req.EnvironmentUid || row.PlacementGeneration != req.PlacementGeneration || !match || row.Continuation.GetHarnessStoreUid() != req.HarnessStoreUid {
		return nil, status.Error(codes.PermissionDenied, "native journal placement changed")
	}
	return &journalpb.CheckJournalExporterResponse{}, nil
}

// attachTarget also returns the Identity the destination names now: the Session's, with its name.
func (s *Service) attachTarget(ctx context.Context, caller store.Caller, row *store.Session, handoff *store.Handoff) (harnessHostTarget, *identitypb.Identity, error) {
	var zero harnessHostTarget
	current, err := s.environment(ctx, handoff.DestinationUID)
	if err != nil {
		return zero, nil, err
	}
	var identity *identitypb.Identity
	if c, ok := caller.(store.IdentityCaller); ok {
		identity, err = s.authorizeIdentityPlacement(ctx, c, current)
		if err != nil {
			return zero, nil, err
		}
		if !store.SameIdentity(identity, row.ExecutionIdentity) || !store.SameIdentity(c.Identity, row.ExecutionIdentity) {
			return zero, nil, status.Error(codes.PermissionDenied, "execution Identity required")
		}
	} else {
		var found bool
		identity, found, err = s.executionIdentity(ctx, current)
		if err != nil {
			return zero, nil, rpcerror.Fail(ctx, codes.Unavailable, "destination Identity unavailable", err)
		}
		if !store.Privileged(caller) || !found || !store.SameIdentity(identity, row.ExecutionIdentity) {
			return zero, nil, status.Error(codes.FailedPrecondition, "destination execution Identity changed")
		}
	}
	if current.Deleting || current.Blocker != "" {
		return zero, nil, status.Error(codes.FailedPrecondition, "destination is not ready")
	}
	target, err := s.Host.proxyTarget(current)
	return target, identity, err
}

func (s *Service) AttachSession(ctx context.Context, req *dispatcherpb.AttachSessionRequest) (*dispatcherpb.AttachSessionResponse, error) {
	id, g, uid := req.GetSessionId(), req.GetExpectedGeneration(), req.GetEnvironmentUid()
	if !canonicaluuid.Valid(id) || g < 1 || !canonicaluuid.Valid(uid) {
		return nil, status.Error(codes.InvalidArgument, "Session ID, positive generation and exact destination required")
	}
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	row, err := s.Store.GetSessionForCaller(ctx, id, caller)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	if s.Host == nil {
		return nil, status.Error(codes.FailedPrecondition, "reattachment disabled")
	}
	conflict := status.Error(codes.FailedPrecondition, "Session placement or handoff changed")
	h, err := s.Store.ReadHandoff(ctx, id, g)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, apiError(ctx, err)
	}
	if h != nil && h.DestinationUID != uid {
		return nil, conflict
	}
	if h == nil || !h.Completed {
		if row.PlacementGeneration != g || row.ClosedAt != nil || !row.RetainDetachedInput || row.EnvironmentUID == uid || row.Continuation.GetNativeSessionId() == "" || row.Continuation.GetHarnessStoreUid() == "" {
			return nil, conflict
		}
		fresh := h == nil
		if fresh {
			h = &store.Handoff{SessionID: id, Generation: g, PreviousUID: row.EnvironmentUID, DestinationUID: uid}
		} else if h.PreviousUID != row.EnvironmentUID {
			return nil, conflict
		}
		target, identity, err := s.attachTarget(ctx, caller, row, h)
		if err != nil {
			return nil, err
		}
		inspect := &harnesshostpb.InspectHandoffRequest{
			SessionId: id, ExecutionIdentity: identity, DestinationEnvironmentUid: uid,
			Previous: &harnesshostpb.DeliveryGuard{Continuation: row.Continuation, PlacementGeneration: g, EnvironmentUid: row.EnvironmentUID},
		}
		if fresh {
			err = target.withClient(ctx, func(ctx context.Context, client harnesshostpb.HarnessHostClient) error {
				_, err := client.InspectHandoff(ctx, inspect)
				return err
			})
			if err != nil {
				return nil, err
			}
			if err := s.Store.BeginHandoff(ctx, h, caller); err != nil {
				return nil, apiError(ctx, err)
			}
			// RestoreHandoff carries the inspected Identity; the recheck only proves it is still current.
			target, _, err = s.attachTarget(ctx, caller, row, h)
			if err != nil {
				return nil, err
			}
		}
		err = target.withClient(ctx, func(ctx context.Context, client harnesshostpb.HarnessHostClient) error {
			result, err := client.RestoreHandoff(ctx, &harnesshostpb.RestoreHandoffRequest{Handoff: inspect})
			if err != nil {
				return err
			}
			if result.GetPlacementGeneration() != g+1 {
				return conflict
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if err := s.Store.CompleteHandoff(ctx, h, caller); err != nil {
			return nil, apiError(ctx, err)
		}
	}
	row, err = s.Store.GetSessionForCaller(ctx, id, caller)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	if row.PlacementGeneration != g+1 || row.EnvironmentUID != uid {
		return nil, conflict
	}
	session, err := s.describeSession(ctx, row)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	return &dispatcherpb.AttachSessionResponse{Session: session}, nil
}
