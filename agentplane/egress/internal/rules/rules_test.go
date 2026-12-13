package rules

import (
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	description = "a token for the bot account, which can write to its own repositories"
	secretValue = "the-real-credential"
)

var kube *kubeapiserver.Server

func TestMain(m *testing.M) {
	os.Exit(policyservice.RunTests(func() int {
		return kubeapiserver.Run(m, func(server *kubeapiserver.Server) error {
			kube = server
			return nil
		})
	}))
}

var (
	githubCredential = resources.Credential{
		UID:         testCredentialUID("github-pat"),
		Name:        "github-pat",
		Description: description,
		Source:      resources.SecretKey{Name: "vault-entry", Key: "credential-key"},
		Targets: []resources.Target{
			resources.SchemeToken{Header: "Authorization", Scheme: "Bearer"},
			resources.BasicPassword{Header: "Authorization"},
		},
	}
	githubRule = policyapi.Rule{
		Type: resources.EgressRuleType, Hosts: []string{"api.github.com"}, Methods: []string{"GET", "POST"},
		Paths: []string{"/repos/**"}, CredentialRef: &policyapi.CredentialRef{Name: githubCredential.Name, UID: githubCredential.UID},
	}
	openRule = policyapi.Rule{Type: resources.EgressRuleType, Hosts: []string{"*.example.com"}}
)

func policySet(namespace, name string, rules ...policyapi.Rule) *policyapi.PolicySet {
	return &policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, UID: types.UID(testPolicySetUID(name))},
		Spec:       policyapi.PolicySetSpec{Rules: rules},
	}
}

func testCredentialUID(name string) string { return "test-credential-" + name }

func testPolicySetUID(name string) string { return "test-policy-set-" + name }

func binding(namespace string, identity auth.Identity, name string, sets ...string) *policyapi.PolicyBinding {
	refs := make([]policyapi.SetReference, len(sets))
	for i, set := range sets {
		refs[i] = policyapi.SetReference{Name: set, UID: testPolicySetUID(set)}
	}
	return &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: policyapi.PolicyBindingSpec{
			Subject:       policyapi.Subject{Identity: &policyapi.IdentityRef{Name: identity.Name, UID: identity.UID}},
			PolicySetRefs: refs,
		},
	}
}

func githubIndex(caller auth.Identity, namespace string) *policy.Index {
	index := policy.NewIndex()
	index.Rules.PutIdentity(caller)
	index.Rules.PutPolicySet(policySet(namespace, "github", githubRule, openRule))
	index.Rules.PutPolicySet(policySet(namespace, "other-only", openRule))
	index.Rules.PutBinding(binding(namespace, caller, "b-sb", "github"))
	index.Rules.PutBinding(binding(namespace, auth.Identity{Name: "other", UID: "test-identity-other"}, "b-other", "other-only"))
	index.PutCredential(githubCredential)
	index.PutSecret(resources.NewSecret("vault-entry", map[string]string{"credential-key": secretValue}))
	return index
}
