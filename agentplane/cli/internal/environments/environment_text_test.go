package environments

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
)

func TestEnvironmentTextShowsBoundIdentity(t *testing.T) {
	identityUID := "environment-identity-uid"
	text := environmentText(&environmentpb.EnvironmentDescriptor{
		IdentityUid: &identityUID,
	})
	if !strings.Contains(text, "identity_uid=environment-identity-uid") {
		t.Fatalf("environment text = %q; want bound Identity", text)
	}
	if strings.Contains(text, "account=") {
		t.Fatalf("environment text = %q; must not imply the Identity-backed Environment runs as its ServiceAccount", text)
	}
}

func TestEnvironmentTextOmitsUnavailablePolicySubject(t *testing.T) {
	text := environmentText(&environmentpb.EnvironmentDescriptor{})
	if strings.Contains(text, "account=") || strings.Contains(text, "identity_uid=") {
		t.Fatalf("environment text = %q; should not print an empty policy subject", text)
	}
}
