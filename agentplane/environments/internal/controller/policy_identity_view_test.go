package sandboxcontroller

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// identityView is the PolicyService view of namespace's Identities in objects, current on return. It follows later
// Identity changes asynchronously, as in production.
func identityView(t *testing.T, objects client.WithWatch, namespace string) IdentityView {
	t.Helper()
	return policyservicetesting.IdentityView(t, objects, namespace, peertls.SandboxControllerURI)
}
