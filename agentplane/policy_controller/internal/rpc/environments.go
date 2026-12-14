package rpc

import (
	"context"
	"log/slog"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// EnvironmentReader is the EnvironmentService read behind the Sandbox checks: one exact Environment incarnation,
// NotFound when it is gone or replaced, and its deletion request while it is being torn down.
type EnvironmentReader interface {
	GetEnvironment(ctx context.Context, request *environmentpb.GetEnvironmentRequest, options ...grpc.CallOption) (*environmentpb.EnvironmentDescriptor, error)
}

// liveSandbox is what the Sandbox checks need of one Environment incarnation.
type liveSandbox struct {
	// identity is the Identity the Environment acts as; empty when it names none.
	identity string
	deleting bool
}

var errSandboxNotFound = status.Error(codes.NotFound, "Sandbox not found")

// sandbox reads the exact Environment incarnation: errSandboxNotFound when it is gone or replaced, Unavailable when
// Environments cannot answer, and errSandboxEvidenceUnavailable when this Policy Controller reads no Environments.
func (s *Service) sandbox(ctx context.Context, namespace, name, uid string) (liveSandbox, error) {
	if s.environments == nil {
		return liveSandbox{}, errSandboxEvidenceUnavailable
	}
	descriptor, err := s.environments.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{
		Environment: &environmentpb.EnvironmentSelector{Uid: uid},
	})
	if status.Code(err) == codes.NotFound {
		return liveSandbox{}, errSandboxNotFound
	}
	if err != nil {
		if ctx.Err() != nil {
			return liveSandbox{}, status.FromContextError(ctx.Err()).Err()
		}
		slog.ErrorContext(ctx, "PolicyService Environment read failed", "error", err)
		return liveSandbox{}, status.Error(codes.Unavailable, "Sandbox is unavailable")
	}
	target := descriptor.GetTarget()
	if uid == "" || target.GetUid() != uid || target.GetNamespace() != namespace || target.GetName() != name {
		return liveSandbox{}, errSandboxNotFound
	}
	return liveSandbox{
		identity: descriptor.GetIdentityName(),
		deleting: descriptor.GetObservedState().GetDeletionRequestedAt() != nil,
	}, nil
}
