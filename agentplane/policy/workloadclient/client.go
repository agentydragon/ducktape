// Package workloadclient resolves receiver-verified workload certificates through the configured reader.
package workloadclient

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	policyworkload "github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"google.golang.org/grpc"
	"k8s.io/client-go/rest"
)

type policyLookup interface {
	ResolveWorkloadCredential(context.Context, *policypb.ResolveWorkloadCredentialRequest, ...grpc.CallOption) (*policypb.ResolveWorkloadCredentialResponse, error)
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
	return policyworkload.Records(policy, namespaces)
}

// SVIDResolver constructs the same receiver admission adapter for either registration reader.
func SVIDResolver(usePolicyService bool, policy policyLookup, kube *rest.Config, namespaces []string, identities resolver.IdentityUIDReader) (*auth.SVIDResolver, error) {
	records, err := Records(usePolicyService, policy, kube, namespaces, identities)
	if err != nil {
		return nil, err
	}
	return auth.NewSVIDResolverWithRecords(records)
}
