package rpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ValidateWorkloadReaders rejects invalid service callers and scopes outside the issuer's inventory.
func ValidateWorkloadReaders(scoped map[string][]string, issuerNamespaces []string) error {
	if err := auth.ValidateServiceCallers(slices.Sorted(maps.Keys(scoped))); err != nil {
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

// ConfigureWorkloadResolution installs the resolver and its separate per-service namespace grants before serving.
func (s *Service) ConfigureWorkloadResolution(scoped map[string][]string) error {
	if err := ValidateWorkloadReaders(scoped, s.workloadNamespaces); err != nil {
		return err
	}
	s.workloadReaderNamespaces = make(map[string][]string, len(scoped))
	for caller, namespaces := range scoped {
		s.workloadReaderNamespaces[caller] = slices.Clone(namespaces)
	}
	if len(s.workloadReaderNamespaces) == 0 || len(s.workloadNamespaces) == 0 {
		return nil
	}
	var err error
	s.workloadResolver, err = resolver.New(postgresRegistrations{s.policies}, s.workloadNamespaces, s)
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
	out := &policypb.ResolveWorkloadCredentialResponse{}
	env := resolved.Environment
	if request.GetUidOnly() {
		// Egress must not admit a bound workload before its Pod is known.
		// A standing registration has neither a binding nor a Pod.
		if service.Caller.SPIFFEID == peertls.EgressProxyURI && resolved.Binding != nil && resolved.Pod == nil {
			return nil, status.Error(codes.NotFound, "current workload credential not found")
		}
		out.IdentityUid = string(resolved.Subject.UID)
		if env != nil {
			uid := string(env.UID)
			out.EnvironmentUid = &uid
		}
		return out, nil
	}
	if request.GetExactProof() {
		out.Subject = &identitypb.Identity{Name: resolved.Subject.Name, Uid: string(resolved.Subject.UID)}
		if env != nil {
			out.Environment = &resourcepb.SandboxTarget{Name: env.Name, Uid: string(env.UID)}
		}
	} else {
		// Keep old verifiers functional while PolicyService and its callers roll independently.
		out.Identity = &policypb.PolicyResourceIdentity{Namespace: s.namespace, Name: resolved.Subject.Name, Uid: string(resolved.Subject.UID)}
		if env != nil {
			out.Owner = &kubernetespb.OwnerReference{
				ApiVersion: reference.EnvironmentAPIVersion, Kind: reference.SandboxKind, Name: env.Name, Uid: string(env.UID), Controller: true,
			}
		}
	}
	switch binding := resolved.Binding.(type) {
	case nil:
	case registration.PodIncarnation:
		out.AcceptedBinding = &policypb.ResolveWorkloadCredentialResponse_PodUid{PodUid: string(binding.UID)}
	case registration.VMIIncarnation:
		out.AcceptedBinding = &policypb.ResolveWorkloadCredentialResponse_VmiUid{VmiUid: string(binding.UID)}
	default:
		return nil, status.Error(codes.NotFound, "current workload credential not found")
	}
	if pod := resolved.Pod; pod != nil {
		out.Pod = &policypb.ResolvedWorkloadPod{Name: pod.Name, Uid: string(pod.UID)}
	}
	return out, nil
}
