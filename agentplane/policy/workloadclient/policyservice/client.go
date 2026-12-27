// Package policyservice resolves receiver-verified workload certificates through PolicyService.
package policyservice

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/types"
)

// Lookup is the PolicyService workload credential lookup used by receiver listeners.
type Lookup interface {
	ResolveWorkloadCredential(context.Context, *policypb.ResolveWorkloadCredentialRequest, ...grpc.CallOption) (*policypb.ResolveWorkloadCredentialResponse, error)
}

type client struct {
	policy     Lookup
	namespaces []string
	labels     auth.IdentityUIDReader
}

// Records constructs a PolicyService-backed reader for exactly the listed namespaces.
func Records(policy Lookup, namespaces []string) (resolver.PeerResolver, error) {
	return records(policy, namespaces, nil)
}

// RecordsWithLabels uses an independent live directory for attribution and
// name-based policy selectors. The proof itself contains only UIDs.
func RecordsWithLabels(policy Lookup, namespaces []string, labels auth.IdentityUIDReader) (resolver.PeerResolver, error) {
	if labels == nil {
		return nil, errors.New("Identity directory required")
	}
	return records(policy, namespaces, labels)
}

func records(policy Lookup, namespaces []string, labels auth.IdentityUIDReader) (resolver.PeerResolver, error) {
	if policy == nil || len(namespaces) == 0 || slices.Contains(namespaces, "") {
		return nil, errors.New("workload resolution needs a PolicyService client and non-empty served namespaces")
	}
	return &client{policy: policy, labels: labels, namespaces: slices.Clone(namespaces)}, nil
}

// SVIDResolver constructs a workload SVID admission adapter without a Kubernetes client dependency.
func SVIDResolver(policy Lookup, namespaces []string, labels auth.IdentityUIDReader) (*auth.SVIDResolver, error) {
	records, err := RecordsWithLabels(policy, namespaces, labels)
	if err != nil {
		return nil, err
	}
	return auth.NewSVIDResolverWithRecords(records)
}

func (c *client) Resolve(ctx context.Context, leaf *x509.Certificate) (resolver.Peer, error) {
	id, err := resolver.WorkloadIDFromCertificate(leaf)
	if err != nil {
		return resolver.Peer{}, err
	}
	if !slices.Contains(c.namespaces, id.Namespace) {
		return resolver.Peer{}, fmt.Errorf("%w: namespace %q is not served", resolver.ErrRefused, id.Namespace)
	}
	uri, _ := id.URI() // WorkloadIDFromCertificate accepted the canonical URI.
	response, err := c.policy.ResolveWorkloadCredential(ctx, &policypb.ResolveWorkloadCredentialRequest{Uri: uri, ExactProof: true, UidOnly: true})
	switch status.Code(err) {
	case codes.OK:
		peer, err := resolvedPeer(id, response)
		if err != nil {
			return resolver.Peer{}, err
		}
		if c.labels != nil {
			name, found, err := c.labels.GetIdentityName(ctx, string(peer.Subject.UID))
			if err != nil {
				return resolver.Peer{}, fmt.Errorf("%w: lookup Identity label: %w", resolver.ErrUnavailable, err)
			}
			if !found {
				return resolver.Peer{}, resolver.ErrRefused
			}
			peer.Subject.Name = name
		}
		return peer, nil
	case codes.InvalidArgument, codes.NotFound:
		return resolver.Peer{}, fmt.Errorf("%w: %w", resolver.ErrRefused, err)
	default:
		// Authentication of this service and availability of the RPC are separate from
		// authentication of the workload at the receiver.
		return resolver.Peer{}, fmt.Errorf("%w: %w", resolver.ErrUnavailable, err)
	}
}

func resolvedPeer(id workloadid.ID, response *policypb.ResolveWorkloadCredentialResponse) (resolver.Peer, error) {
	malformed := fmt.Errorf("%w: PolicyService returned incomplete workload proof", resolver.ErrUnavailable)
	peer := resolver.Peer{Workload: id}
	if response != nil && (response.IdentityUid != "" || response.EnvironmentUid != nil) {
		if response.GetIdentityUid() == "" || response.GetSubject() != nil || response.GetEnvironment() != nil || response.GetIdentity() != nil || response.GetOwner() != nil || response.GetAcceptedBinding() != nil || response.GetPod() != nil {
			return resolver.Peer{}, malformed
		}
		peer.Subject.UID = types.UID(response.GetIdentityUid())
		if response.EnvironmentUid != nil {
			if response.GetEnvironmentUid() == "" {
				return resolver.Peer{}, malformed
			}
			peer.Environment = &registration.Environment{UID: types.UID(response.GetEnvironmentUid())}
		}
		return peer, nil
	}
	if subject := response.GetSubject(); subject != nil {
		if response.GetIdentity() != nil || response.GetOwner() != nil {
			return resolver.Peer{}, malformed
		}
		peer.Subject = registration.Identity{Name: subject.GetName(), UID: types.UID(subject.GetUid())}
		if env := response.GetEnvironment(); env != nil {
			peer.Environment = &registration.Environment{Name: env.GetName(), UID: types.UID(env.GetUid())}
		}
	} else {
		// A pre-upgrade server returns only the legacy pair. Never combine proofs.
		identity := response.GetIdentity()
		if identity.GetNamespace() == "" || response.GetEnvironment() != nil {
			return resolver.Peer{}, malformed
		}
		peer.Subject = registration.Identity{Name: identity.GetName(), UID: types.UID(identity.GetUid())}
		if owner := response.GetOwner(); owner != nil {
			if !owner.GetController() || owner.GetApiVersion() != reference.EnvironmentAPIVersion || owner.GetKind() != reference.SandboxKind {
				return resolver.Peer{}, malformed
			}
			peer.Environment = &registration.Environment{Name: owner.GetName(), UID: types.UID(owner.GetUid())}
		}
	}
	if peer.Subject.Name == "" || peer.Subject.UID == "" {
		return resolver.Peer{}, malformed
	}
	switch binding := response.GetAcceptedBinding().(type) {
	case *policypb.ResolveWorkloadCredentialResponse_PodUid:
		if binding.PodUid == "" {
			return resolver.Peer{}, malformed
		}
		peer.Binding = registration.PodIncarnation{UID: types.UID(binding.PodUid)}
	case *policypb.ResolveWorkloadCredentialResponse_VmiUid:
		if binding.VmiUid == "" {
			return resolver.Peer{}, malformed
		}
		peer.Binding = registration.VMIIncarnation{UID: types.UID(binding.VmiUid)}
	}
	if env := peer.Environment; env != nil && (env.Name == "" || env.UID == "" || peer.Binding == nil) {
		return resolver.Peer{}, malformed
	}
	if pod := response.GetPod(); pod != nil {
		uid := types.UID(pod.GetUid())
		bound, onPod := peer.Binding.(registration.PodIncarnation)
		if pod.GetName() == "" || uid == "" || peer.Binding == nil || (onPod && bound.UID != uid) {
			return resolver.Peer{}, malformed
		}
		peer.Pod = &registration.Pod{Name: pod.GetName(), UID: uid}
	}
	return peer, nil
}
