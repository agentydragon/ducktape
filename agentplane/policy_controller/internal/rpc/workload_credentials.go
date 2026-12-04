package rpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ValidateWorkloadReaders rejects overlapping grants and scopes outside the issuer's inventory.
func ValidateWorkloadReaders(legacy []string, scoped map[string][]string, issuerNamespaces []string) error {
	if err := auth.ValidateServiceCallers(slices.Concat(legacy, slices.Sorted(maps.Keys(scoped)))); err != nil {
		return fmt.Errorf("invalid PolicyService workload reader grants: %w", err)
	}
	for caller, namespaces := range scoped {
		if len(namespaces) == 0 {
			return fmt.Errorf("workload reader %q requires at least one namespace", caller)
		}
		for _, namespace := range namespaces {
			if !slices.Contains(issuerNamespaces, namespace) {
				return fmt.Errorf("workload reader namespace must also be an issuer namespace: %q", namespace)
			}
		}
	}
	return nil
}

// ConfigureWorkloadResolution installs the resolver and its separate service allowlist before serving.
// The Kubernetes client reads the authoritative registration directly, never from the manager cache.
func (s *Service) ConfigureWorkloadResolution(legacy []string, scoped map[string][]string) error {
	if err := ValidateWorkloadReaders(legacy, scoped, s.workloadNamespaces); err != nil {
		return err
	}
	s.workloadReaderNamespaces = make(map[string][]string, len(legacy)+len(scoped))
	for _, caller := range legacy {
		s.workloadReaderNamespaces[caller] = s.workloadNamespaces
	}
	for caller, namespaces := range scoped {
		s.workloadReaderNamespaces[caller] = slices.Clone(namespaces)
	}
	if len(s.workloadReaderNamespaces) == 0 || s.objects == nil || len(s.workloadNamespaces) == 0 {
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
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	service, ok := admission.(auth.ServiceAdmission)
	if !ok {
		return nil, status.Error(codes.PermissionDenied, "workload reader service required")
	}
	namespaces, granted := s.workloadReaderNamespaces[service.Caller.SPIFFEID]
	if !granted {
		return nil, status.Error(codes.PermissionDenied, "workload reader service required")
	}
	if s.workloadResolver == nil {
		return nil, status.Error(codes.Unavailable, "workload credential lookup is not configured")
	}
	if !slices.Contains(s.workloadNamespaces, id.Namespace) {
		return nil, status.Error(codes.NotFound, "current workload credential not found")
	}
	if !slices.Contains(namespaces, id.Namespace) {
		return nil, status.Error(codes.PermissionDenied, "service cannot resolve workload credentials in that namespace")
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
