package session

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
)

// The sampler delegates to Agentplane's LLM ingress for the execution Identity. Direct bearer
// connections are never delegated to.
func TestProviderAuthorizationDelegatesOnlyForAnIdentityOnTheAgentplaneIngress(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "workload-token")
	if err := os.WriteFile(tokenFile, []byte("test-workload-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	connection := func(kind string) *samplerconfig.Connection {
		return &samplerconfig.Connection{BaseUrl: proto.String("https://llm-ingress.test"), Auth: &samplerconfig.Auth{Type: proto.String(kind), CredentialFile: proto.String(tokenFile)}}
	}
	identity := &identitypb.Identity{Name: "test-session-identity", Uid: "test-identity-uid"}
	const sessionID = "00000000-0000-4000-8000-000000000042"
	attribution := providerAttribution{
		SessionID: sessionID, Identity: identity,
		StepID: "00000000-0000-4000-8000-000000000043", AttemptID: "00000000-0000-4000-8000-000000000044", AttemptNo: 2,
	}

	authorization, headers, err := providerAuthorization(connection(samplersettings.AuthTypeAgentplaneIngress), attribution)
	if err != nil {
		t.Fatal(err)
	}
	if authorization != auth.DelegatedScheme+" test-workload-token" || headers["x-agentplane-session-id"] != "" {
		t.Fatalf("delegated call: authorization %q headers %v", authorization, headers)
	}
	encoded, err := base64.StdEncoding.DecodeString(headers[auth.DelegationMetadataKey])
	if err != nil {
		t.Fatal(err)
	}
	envelope := &delegationpb.Delegation{}
	if err := proto.Unmarshal(encoded, envelope); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(envelope.GetIdentity(), identity) || envelope.GetSession().GetSessionId() != sessionID || envelope.GetAction() != nil {
		t.Fatalf("envelope = %v, want %v acting for Session %s", envelope, identity, sessionID)
	}
	for name, want := range map[string]string{
		"x-agentplane-step-id": attribution.StepID, "x-agentplane-attempt-id": attribution.AttemptID, "x-agentplane-attempt-no": "2",
	} {
		if headers[name] != want {
			t.Fatalf("header %s = %q, want %q", name, headers[name], want)
		}
	}
	incomplete := attribution
	incomplete.AttemptNo = 0
	if _, _, err := providerAuthorization(connection(samplersettings.AuthTypeAgentplaneIngress), incomplete); err == nil {
		t.Fatal("Agentplane ingress accepted a call that does not name its attempt")
	}

	if _, _, err := providerAuthorization(connection(samplersettings.AuthTypeAgentplaneIngress), providerAttribution{SessionID: sessionID}); err == nil {
		t.Fatal("Agentplane ingress accepted a Session without its execution Identity")
	}
	authorization, headers, err = providerAuthorization(connection(samplersettings.AuthTypeBearer), attribution)
	if err != nil {
		t.Fatal(err)
	}
	if authorization != "Bearer test-workload-token" || headers["x-agentplane-session-id"] != sessionID || headers[auth.DelegationMetadataKey] != "" || headers["x-agentplane-step-id"] != "" {
		t.Fatalf("direct call: authorization %q headers %v", authorization, headers)
	}
}

func TestProviderAuthorizationUsesCentralSamplerSVIDAndRetainsTypedDelegation(t *testing.T) {
	connection := &samplerconfig.Connection{
		BaseUrl: proto.String("https://llm-ingress.test"),
		Auth:    &samplerconfig.Auth{Type: proto.String(samplersettings.AuthTypeAgentplaneIngress)},
		Tls: &peertlsconfig.ClientTLS{
			CaFile: proto.String("/run/agentplane/ca.pem"), ServerUri: proto.String(peertls.LLMIngressURI),
			CertFile: proto.String("/run/agentplane/svid/tls.crt"), KeyFile: proto.String("/run/agentplane/svid/tls.key"), ClientUri: proto.String(peertls.CentralSamplerURI),
		},
	}
	identity := &identitypb.Identity{Name: "test-session-identity", Uid: "test-identity-uid"}
	const sessionID = "00000000-0000-4000-8000-000000000042"

	authorization, headers, err := providerAuthorization(connection, providerAttribution{
		SessionID: sessionID, Identity: identity,
		StepID: "00000000-0000-4000-8000-000000000043", AttemptID: "00000000-0000-4000-8000-000000000044", AttemptNo: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if authorization != "" || headers["x-agentplane-session-id"] != "" {
		t.Fatalf("SVID call: authorization %q headers %v", authorization, headers)
	}
	encoded, err := base64.StdEncoding.DecodeString(headers[auth.DelegationMetadataKey])
	if err != nil {
		t.Fatal(err)
	}
	envelope := &delegationpb.Delegation{}
	if err := proto.Unmarshal(encoded, envelope); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(envelope.GetIdentity(), identity) || envelope.GetSession().GetSessionId() != sessionID || envelope.GetAction() != nil {
		t.Fatalf("SVID delegation envelope = %v, want %v acting for Session %s", envelope, identity, sessionID)
	}
}
