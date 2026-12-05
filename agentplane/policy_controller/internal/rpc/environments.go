package rpc

import (
	"context"
	"log/slog"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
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
		Target: &identitypb.EnvironmentTarget{Namespace: namespace, Name: name, Uid: uid},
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
	return liveSandbox{
		identity: descriptor.GetIdentityName(),
		deleting: descriptor.GetObservedState().GetDeletionRequestedAt() != nil,
	}, nil
}

// CLEANUP(added 2026-12-05): Remove KubernetesEnvironments, and require environment_service, once the Python test
// launches of the Policy Controller (testing/policy_controller_process.py) name an EnvironmentService. Staging's
// settings and the Go test fixtures already do; the Sandbox checks then read only EnvironmentService.

// KubernetesEnvironments answers the Sandbox checks from Sandbox custom resources, for a Policy Controller whose
// settings name no environment_service.
func KubernetesEnvironments(objects client.Reader) EnvironmentReader {
	return kubernetesEnvironments{objects: objects}
}

type kubernetesEnvironments struct {
	objects client.Reader
}

func (k kubernetesEnvironments) GetEnvironment(ctx context.Context, request *environmentpb.GetEnvironmentRequest, _ ...grpc.CallOption) (*environmentpb.EnvironmentDescriptor, error) {
	target := request.GetTarget()
	var sandbox sandboxapi.Sandbox
	if err := k.objects.Get(ctx, types.NamespacedName{Namespace: target.GetNamespace(), Name: target.GetName()}, &sandbox); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, status.Error(codes.NotFound, "environment not found")
		}
		return nil, err
	}
	if sandbox.UID != types.UID(target.GetUid()) {
		return nil, status.Error(codes.NotFound, "environment not found")
	}
	descriptor := &environmentpb.EnvironmentDescriptor{Target: target, ObservedState: &environmentpb.EnvironmentObservedState{}}
	if sandbox.Spec.Identity != nil {
		descriptor.IdentityName = proto.String(sandbox.Spec.Identity.Name)
	}
	if sandbox.DeletionTimestamp != nil {
		descriptor.ObservedState.DeletionRequestedAt = timestamppb.New(sandbox.DeletionTimestamp.Time)
	}
	return descriptor, nil
}
