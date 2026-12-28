package rules

import (
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policytest"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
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
		UID:         policytest.CredentialUID("github-pat"),
		Name:        "github-pat",
		Description: description,
		Source:      resources.SecretKey{Name: "vault-entry", Key: "credential-key"},
		Targets: []resources.Target{
			resources.SchemeToken{Header: "Authorization", Scheme: "Bearer"},
			resources.BasicPassword{Header: "Authorization"},
		},
	}
	githubRule = &resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"api.github.com"}, Methods: []string{"GET", "POST"}, Paths: []string{"/repos/**"}, CredentialRef: &resourcepb.CredentialRef{Name: githubCredential.Name, Uid: githubCredential.UID}}}}
	openRule   = &resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"*.example.com"}}}}
)

func binding(namespace string, identity auth.Identity, name string, sets ...string) *policypb.PolicyBinding {
	return &policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: name, Namespace: namespace},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identity.UID}}},
			PolicySetRefs: policytest.SetRefs(sets...),
		},
	}
}

func githubIndex(caller auth.Identity, namespace string) *policy.Index {
	index := policy.NewIndex()
	index.Rules.PutIdentity(caller.UID)
	index.Rules.PutPolicySet(policytest.Set(namespace, "github", githubRule, openRule))
	index.Rules.PutPolicySet(policytest.Set(namespace, "other-only", openRule))
	index.Rules.PutBinding(binding(namespace, caller, "b-sb", "github"))
	index.Rules.PutBinding(binding(namespace, auth.Identity{Name: "other", UID: "test-identity-other"}, "b-other", "other-only"))
	index.PutCredential(githubCredential)
	index.PutSecret(resources.NewSecret("vault-entry", map[string]string{"credential-key": secretValue}))
	return index
}
