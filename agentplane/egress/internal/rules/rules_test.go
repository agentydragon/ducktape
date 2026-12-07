package rules

import (
	"os"
	"testing"

	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"

	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"
	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
		Name:        "github-pat",
		Description: description,
		Source:      &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: "vault-entry", Key: "credential-key"}}},
		Targets: []*egressrulespb.Target{
			{Method: egressrulespb.Target_METHOD_SCHEME_TOKEN, Header: proto.String("Authorization"), Scheme: proto.String("Bearer")},
			{Method: egressrulespb.Target_METHOD_BASIC_PASSWORD, Header: proto.String("Authorization")},
		},
	}
	githubRule = policyapi.Rule{
		Type: resources.EgressRuleType, Hosts: []string{"api.github.com"}, Methods: []string{"GET", "POST"},
		Paths: []string{"/repos/**"}, CredentialRef: &policyapi.CredentialRef{Name: githubCredential.Name},
	}
	openRule = policyapi.Rule{Type: resources.EgressRuleType, Hosts: []string{"*.example.com"}}
)

func policySet(namespace, name string, rules ...policyapi.Rule) *policyapi.PolicySet {
	return &policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       policyapi.PolicySetSpec{Rules: rules},
	}
}

func binding(namespace, identity, name string, sets ...string) *policyapi.PolicyBinding {
	return &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: policyapi.PolicyBindingSpec{
			Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: identity}}, PolicySets: sets,
		},
	}
}

func githubIndex(caller auth.Identity, namespace string) *policy.Index {
	index := policy.NewIndex()
	index.Rules.PutIdentity(caller)
	index.Rules.PutPolicySet(policySet(namespace, "github", githubRule, openRule))
	index.Rules.PutPolicySet(policySet(namespace, "other-only", openRule))
	index.Rules.PutBinding(binding(namespace, "sb", "b-sb", "github"))
	index.Rules.PutBinding(binding(namespace, "other", "b-other", "other-only"))
	index.PutCredential(githubCredential)
	index.PutSecret(resources.NewSecret("vault-entry", map[string]string{"credential-key": secretValue}))
	return index
}
