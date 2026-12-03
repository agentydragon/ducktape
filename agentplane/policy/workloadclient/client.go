// Package workloadclient resolves receiver-verified workload certificates through PolicyService.
package workloadclient

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
)

type policyLookup interface {
	ResolveWorkloadCredential(context.Context, *policypb.ResolveWorkloadCredentialRequest, ...grpc.CallOption) (*policypb.ResolveWorkloadCredentialResponse, error)
}

type client struct {
	policy     policyLookup
	namespaces []string
}

// Records selects exactly one live reader at startup. A PolicyService refusal or outage cannot
// fall through to Kubernetes, even while the old reader's RBAC is still deployed.
func Records(usePolicyService bool, policy policyLookup, kube *rest.Config, namespaces []string, identities resolver.IdentityUIDReader) (resolver.PeerResolver, error) {
	if !usePolicyService {
		if kube == nil {
			return nil, errors.New("direct workload registration reads require Kubernetes client configuration")
		}
		return resolver.NewKubernetes(kube, namespaces, identities)
	}
	if policy == nil || len(namespaces) == 0 || slices.Contains(namespaces, "") {
		return nil, errors.New("workload resolution needs a PolicyService client and non-empty served namespaces")
	}
	return &client{policy: policy, namespaces: slices.Clone(namespaces)}, nil
}

// SVIDResolver constructs the same receiver admission adapter for either registration reader.
func SVIDResolver(usePolicyService bool, policy policyLookup, kube *rest.Config, namespaces []string, identities resolver.IdentityUIDReader) (*auth.SVIDResolver, error) {
	records, err := Records(usePolicyService, policy, kube, namespaces, identities)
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
	response, err := c.policy.ResolveWorkloadCredential(ctx, &policypb.ResolveWorkloadCredentialRequest{Uri: uri})
	switch status.Code(err) {
	case codes.OK:
		return resolvedPeer(id, response)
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
	identity := response.GetIdentity()
	if identity.GetName() == "" || identity.GetUid() == "" || identity.GetNamespace() == "" {
		return resolver.Peer{}, malformed
	}
	peer := resolver.Peer{Workload: id, Subject: resolver.Identity{Name: identity.GetName(), UID: types.UID(identity.GetUid())}}
	switch binding := response.GetAcceptedBinding().(type) {
	case *policypb.ResolveWorkloadCredentialResponse_PodUid:
		if binding.PodUid == "" {
			return resolver.Peer{}, malformed
		}
		peer.Binding = &workloadapi.Binding{PodUID: types.UID(binding.PodUid)}
	case *policypb.ResolveWorkloadCredentialResponse_VmiUid:
		if binding.VmiUid == "" {
			return resolver.Peer{}, malformed
		}
		peer.Binding = &workloadapi.Binding{VMIUID: types.UID(binding.VmiUid)}
	}
	if owner := response.GetOwner(); owner != nil {
		if !owner.GetController() || owner.GetApiVersion() == "" || owner.GetKind() == "" || owner.GetName() == "" ||
			owner.GetUid() == "" || peer.Binding == nil {
			return resolver.Peer{}, malformed
		}
		peer.Owner = &metav1.OwnerReference{
			APIVersion: owner.GetApiVersion(), Kind: owner.GetKind(), Name: owner.GetName(), UID: types.UID(owner.GetUid()),
			Controller: new(true),
		}
	}
	if pod := response.GetPod(); pod != nil {
		uid := types.UID(pod.GetUid())
		if pod.GetName() == "" || uid == "" || peer.Binding == nil || (peer.Binding.PodUID != "" && peer.Binding.PodUID != uid) {
			return resolver.Peer{}, malformed
		}
		peer.Pod = &workloadapi.PodRef{Name: pod.GetName(), UID: uid}
	}
	return peer, nil
}
