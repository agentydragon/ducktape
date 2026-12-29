package rpc

import (
	"context"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// EnvironmentReader is the EnvironmentService read behind the Environment checks: one exact Environment incarnation,
// NotFound when it is gone or replaced, and its deletion request while it is being torn down.
type EnvironmentReader interface {
	GetEnvironment(ctx context.Context, request *environmentpb.GetEnvironmentRequest, options ...grpc.CallOption) (*environmentpb.GetEnvironmentResponse, error)
}

// liveEnvironment is what the Environment checks need of one Environment incarnation.
type liveEnvironment struct {
	name string
	// identityUID is the Identity incarnation the Environment acts as; empty when it names none.
	identityUID string
	deleting    bool
}

func (e liveEnvironment) actsAs(identityUID string) bool {
	return e.identityUID != "" && e.identityUID == identityUID
}

var errEnvironmentNotFound = status.Error(codes.NotFound, "Environment not found")

// environment reads the exact Environment incarnation: errEnvironmentNotFound when it is gone or replaced, Unavailable when
// Environments cannot answer, and errEnvironmentEvidenceUnavailable when this Policy Controller reads no Environments.
func (s *Service) environment(ctx context.Context, uid string) (liveEnvironment, error) {
	if s.environments == nil {
		return liveEnvironment{}, errEnvironmentEvidenceUnavailable
	}
	response, err := s.environments.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: uid,
	})
	if status.Code(err) == codes.NotFound {
		return liveEnvironment{}, errEnvironmentNotFound
	}
	if err != nil {
		if ctx.Err() != nil {
			return liveEnvironment{}, status.FromContextError(ctx.Err()).Err()
		}
		slog.ErrorContext(ctx, "PolicyService Environment read failed", "error", err)
		return liveEnvironment{}, status.Error(codes.Unavailable, "Environment is unavailable")
	}
	descriptor := response.GetEnvironment()
	if uid == "" || descriptor.GetUid() != uid {
		return liveEnvironment{}, errEnvironmentNotFound
	}
	return liveEnvironment{
		name:        descriptor.GetName(),
		identityUID: descriptor.GetIdentityUid(),
		deleting:    descriptor.GetObservedState().GetDeletionRequestedAt() != nil,
	}, nil
}
