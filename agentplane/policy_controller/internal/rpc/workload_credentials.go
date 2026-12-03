package rpc

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ConfigureWorkloadResolution installs the resolver and its separate service allowlist before serving.
// The Kubernetes client reads the authoritative registration directly, never from the manager cache.
func (s *Service) ConfigureWorkloadResolution(readers []string) error {
	s.workloadReaderServices = slices.Clone(readers)
	if len(readers) == 0 || s.objects == nil || len(s.workloadNamespaces) == 0 {
		return nil
	}
	var err error
	s.workloadResolver, err = resolver.New(workloadRecordReader{service: s}, s.workloadNamespaces, s.identities)
	return err
}

func (s *Service) ResolveWorkloadCredential(ctx context.Context, request *policypb.ResolveWorkloadCredentialRequest) (*policypb.ResolveWorkloadCredentialResponse, error) {
	id, err := workloadid.Parse(request.GetUri())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "canonical workload SPIFFE URI is required")
	}
	if s.workloadResolver == nil {
		return nil, status.Error(codes.Unavailable, "workload credential lookup is not configured")
	}
	resolved, err := s.workloadResolver.ResolveID(ctx, id)
	switch {
	case ctx.Err() != nil:
		return nil, status.FromContextError(ctx.Err()).Err()
	case errors.Is(err, resolver.ErrRefused):
		return nil, status.Error(codes.NotFound, "current workload credential not found")
	case err != nil:
		slog.WarnContext(ctx, "resolving workload credential", "error", err)
		return nil, status.Error(codes.Unavailable, "workload credential lookup unavailable")
	}
	out := &policypb.ResolveWorkloadCredentialResponse{
		Identity: &policypb.PolicyResourceIdentity{Namespace: s.namespace, Name: resolved.Subject.Name, Uid: string(resolved.Subject.UID)},
	}
	if owner := resolved.Owner; owner != nil {
		out.Owner = &kubernetespb.OwnerReference{
			ApiVersion: owner.APIVersion, Kind: owner.Kind, Name: owner.Name, Uid: string(owner.UID), Controller: true,
		}
	}
	if binding := resolved.Binding; binding != nil {
		switch {
		case binding.PodUID != "" && binding.VMIUID == "":
			out.AcceptedBinding = &policypb.ResolveWorkloadCredentialResponse_PodUid{PodUid: string(binding.PodUID)}
		case binding.VMIUID != "" && binding.PodUID == "":
			out.AcceptedBinding = &policypb.ResolveWorkloadCredentialResponse_VmiUid{VmiUid: string(binding.VMIUID)}
		default:
			return nil, status.Error(codes.NotFound, "current workload credential not found")
		}
	}
	if pod := resolved.Pod; pod != nil {
		out.Pod = &policypb.ResolvedWorkloadPod{Name: pod.Name, Uid: string(pod.UID)}
	}
	return out, nil
}
