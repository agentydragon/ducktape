package environments

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
)

func TestEnvironmentTextShowsBoundIdentityInsteadOfExecutionAccount(t *testing.T) {
	identityName := "sandbox-identity"
	text := environmentText(&environmentpb.EnvironmentDescriptor{
		IdentityName: &identityName,
		ExecutionAccount: &identitypb.ServiceAccountIdentity{
			Account: &identitypb.ServiceAccount{Namespace: "agentplane", Name: "sandbox"},
			Uid:     "legacy-account-uid",
		},
	})
	if !strings.Contains(text, "identity=sandbox-identity") {
		t.Fatalf("environment text = %q; want bound Identity", text)
	}
	if strings.Contains(text, "account=") {
		t.Fatalf("environment text = %q; must not imply the Identity-backed Sandbox runs as its ServiceAccount", text)
	}
}

func TestEnvironmentTextKeepsLegacyServiceAccount(t *testing.T) {
	text := environmentText(&environmentpb.EnvironmentDescriptor{
		ExecutionAccount: &identitypb.ServiceAccountIdentity{
			Account: &identitypb.ServiceAccount{Namespace: "agentplane", Name: "sandbox"},
			Uid:     "account-uid",
		},
	})
	if !strings.Contains(text, "account=agentplane/sandbox uid=account-uid") {
		t.Fatalf("environment text = %q; want legacy ServiceAccount", text)
	}
}

func TestEnvironmentTextOmitsUnavailablePolicySubject(t *testing.T) {
	text := environmentText(&environmentpb.EnvironmentDescriptor{})
	if strings.Contains(text, "account=") || strings.Contains(text, "identity=") {
		t.Fatalf("environment text = %q; should not print an empty policy subject", text)
	}
}
