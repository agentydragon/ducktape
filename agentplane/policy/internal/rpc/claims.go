package rpc

import (
	"context"
	"errors"
	"io"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// claimViolationTypes are the PreconditionFailure violation types of a refusal for claims, by owner kind.
var claimViolationTypes = map[ClaimOwnerKind]string{
	ClaimOwnerSandbox:    "SandboxClaim",
	ClaimOwnerSession:    "SessionClaim",
	ClaimOwnerConnection: "ConnectionClaim",
}

// claimedRefusal is the FailedPrecondition that refuses deleting a claimed Identity: one violation per claim, its
// type by the claim's owner kind and its subject the claim key.
func claimedRefusal(claimed *identitystore.ClaimedError) error {
	failure := &errdetails.PreconditionFailure{}
	for _, claim := range claimed.Claims {
		failure.Violations = append(failure.Violations, &errdetails.PreconditionFailure_Violation{
			Type: claimViolationTypes[ClaimOwnerKind(claim.OwnerKind)], Subject: claim.Key, Description: "claims this Identity",
		})
	}
	refusal, err := status.New(codes.FailedPrecondition, "Identity is claimed by objects that name it").WithDetails(failure)
	if err != nil {
		return status.Errorf(codes.Internal, "Identity refusal could not be encoded: %v", err)
	}
	return refusal.Err()
}

// callerClaimKind is the claim kind of the calling owner service, from the claim_owner_kinds setting.
func (s *Service) callerClaimKind(ctx context.Context) (ClaimOwnerKind, error) {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return "", err
	}
	service, ok := admitted.(auth.ServiceAdmission)
	if !ok {
		return "", status.Error(codes.Unauthenticated, "service caller required")
	}
	kind, ok := s.claimOwners[service.Caller.SPIFFEID]
	if !ok {
		return "", status.Error(codes.PermissionDenied, "service owns no Identity claims")
	}
	return kind, nil
}

func (s *Service) RegisterIdentityClaim(ctx context.Context, request *policypb.RegisterIdentityClaimRequest) (*policypb.RegisterIdentityClaimResponse, error) {
	kind, err := s.callerClaimKind(ctx)
	if err != nil {
		return nil, err
	}
	return s.registerClaim(ctx, kind, request)
}

func (s *Service) GetClaimedIdentity(ctx context.Context, request *policypb.GetClaimedIdentityRequest) (*policypb.GetClaimedIdentityResponse, error) {
	kind, err := s.callerClaimKind(ctx)
	if err != nil {
		return nil, err
	}
	name, key := request.GetIdentityName(), request.GetClaimKey()
	if name == "" || key == "" {
		return nil, status.Error(codes.InvalidArgument, "identity_name and claim_key are required")
	}
	uid, err := s.getClaimedIdentityUID(ctx, kind, name, key)
	if err != nil {
		return nil, err
	}
	return &policypb.GetClaimedIdentityResponse{Identity: &identitypb.Identity{Name: name, Uid: uid}}, nil
}

func (s *Service) ReleaseIdentityClaim(ctx context.Context, request *policypb.ReleaseIdentityClaimRequest) (*policypb.ReleaseIdentityClaimResponse, error) {
	kind, err := s.callerClaimKind(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.releaseClaim(ctx, kind, request); err != nil {
		return nil, err
	}
	return &policypb.ReleaseIdentityClaimResponse{}, nil
}

func (s *Service) SyncIdentityClaims(stream grpc.ClientStreamingServer[policypb.SyncIdentityClaimsRequest, policypb.SyncIdentityClaimsResponse]) error {
	kind, err := s.callerClaimKind(stream.Context())
	if err != nil {
		return err
	}
	return s.syncClaims(kind, stream)
}

func (s *Service) registerClaim(ctx context.Context, owner ClaimOwnerKind, request *policypb.RegisterIdentityClaimRequest) (*policypb.RegisterIdentityClaimResponse, error) {
	name := request.GetIdentityName()
	if name == "" {
		identity, err := s.mutationIdentity(ctx, name, request.GetIdentityUid())
		if err != nil {
			return nil, err
		}
		name = identity.Name
	}
	uid, err := claimTarget(name, request.GetIdentityUid(), request.GetClaimKey())
	if err != nil {
		return nil, err
	}
	revision, err := s.policies.RegisterClaim(ctx, string(owner), name, uid, request.GetClaimKey())
	switch {
	case errors.Is(err, identitystore.ErrNotFound):
		return nil, status.Error(codes.NotFound, "no live Identity has that name and UID")
	case err != nil:
		return nil, unavailableIdentity(ctx, "claimed", err)
	}
	return &policypb.RegisterIdentityClaimResponse{Revision: revision}, nil
}

func (s *Service) getClaimedIdentityUID(ctx context.Context, owner ClaimOwnerKind, name, key string) (string, error) {
	uid, err := s.policies.GetClaimedIdentityUID(ctx, string(owner), name, key)
	switch {
	case errors.Is(err, identitystore.ErrNotFound):
		return "", status.Error(codes.NotFound, "no live Identity matches this claim")
	case err != nil:
		return "", unavailableIdentity(ctx, "read claim", err)
	}
	return uid, nil
}

func (s *Service) releaseClaim(ctx context.Context, owner ClaimOwnerKind, request *policypb.ReleaseIdentityClaimRequest) error {
	if request.GetClaimKey() == "" {
		return status.Error(codes.InvalidArgument, "claim_key is required")
	}
	uid, err := canonicaluuid.Parse(request.GetIdentityUid())
	if err != nil {
		return status.Error(codes.InvalidArgument, "identity_uid must be a UUID")
	}
	if err := s.policies.ReleaseClaim(ctx, string(owner), uid, request.GetClaimKey()); err != nil {
		return unavailableIdentity(ctx, "released", err)
	}
	return nil
}

// claimTarget validates the fields that name an incarnation and a claim, and returns the UID.
func claimTarget(name, uid, key string) (uuid.UUID, error) {
	if name == "" || key == "" {
		return uuid.Nil, status.Error(codes.InvalidArgument, "identity_name and claim_key are required")
	}
	parsed, err := canonicaluuid.Parse(uid)
	if err != nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "identity_uid must be a UUID")
	}
	return parsed, nil
}

func (s *Service) syncClaims(owner ClaimOwnerKind, stream grpc.ClientStreamingServer[policypb.SyncIdentityClaimsRequest, policypb.SyncIdentityClaimsResponse]) error {
	ctx := stream.Context()
	// The fence is taken before the first chunk is read, so a claim registered once the sync started is never replaced.
	fence, err := s.policies.ClaimFence(ctx)
	if err != nil {
		return unavailableIdentity(ctx, "synced", err)
	}
	var sent []identitystore.SyncClaim
	for last := false; !last; {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return status.Error(codes.InvalidArgument, "claim sync ended without a last chunk; nothing changed")
		}
		if err != nil {
			return err
		}
		for _, claim := range chunk.GetClaims() {
			uid, err := claimTarget(claim.GetIdentityName(), claim.GetIdentityUid(), claim.GetClaimKey())
			if err != nil {
				return err
			}
			sent = append(sent, identitystore.SyncClaim{Name: claim.GetIdentityName(), UID: uid, Key: claim.GetClaimKey()})
		}
		last = chunk.GetLast()
	}
	dead, err := s.policies.SyncClaims(ctx, string(owner), fence, sent)
	if err != nil {
		return unavailableIdentity(ctx, "synced", err)
	}
	response := &policypb.SyncIdentityClaimsResponse{}
	for _, claim := range dead {
		response.Gone = append(response.Gone, &policypb.IdentityClaim{IdentityName: claim.Name, IdentityUid: claim.UID.String(), ClaimKey: claim.Key})
	}
	return stream.SendAndClose(response)
}
