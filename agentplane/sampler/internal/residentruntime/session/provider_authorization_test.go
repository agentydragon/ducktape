package session

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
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
	connection := func(auth *samplerconfig.Auth) *samplerconfig.Connection {
		return &samplerconfig.Connection{BaseUrl: proto.String("https://llm-ingress.test"), Auth: auth}
	}
	ingress := testsupport.AgentplaneIngressAuthFile(tokenFile)
	identity := &identitypb.Identity{Name: "test-session-identity", Uid: "test-identity-uid"}
	const sessionID = "00000000-0000-4000-8000-000000000042"
	attribution := providerAttribution{
		SessionID: sessionID, Identity: identity,
		StepID: "00000000-0000-4000-8000-000000000043", AttemptID: "00000000-0000-4000-8000-000000000044", AttemptNo: 2,
	}

	authorization, headers, err := providerAuthorization(connection(ingress), attribution)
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
	if envelope.GetIdentity().GetUid() != identity.GetUid() || envelope.GetIdentity().GetName() != "" || envelope.GetSession().GetSessionId() != sessionID || envelope.GetAction() != nil {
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
	if _, _, err := providerAuthorization(connection(ingress), incomplete); err == nil {
		t.Fatal("Agentplane ingress accepted a call that does not name its attempt")
	}

	if _, _, err := providerAuthorization(connection(ingress), providerAttribution{SessionID: sessionID}); err == nil {
		t.Fatal("Agentplane ingress accepted a Session without its execution Identity")
	}
	authorization, headers, err = providerAuthorization(connection(testsupport.BearerAuthFile(tokenFile)), attribution)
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
		Auth:    testsupport.AgentplaneIngressAuth(),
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
	if envelope.GetIdentity().GetUid() != identity.GetUid() || envelope.GetIdentity().GetName() != "" || envelope.GetSession().GetSessionId() != sessionID || envelope.GetAction() != nil {
		t.Fatalf("SVID delegation envelope = %v, want %v acting for Session %s", envelope, identity, sessionID)
	}
}

func TestAnthropicDispatchUsesConnectionAuth(t *testing.T) {
	attribution := providerAttribution{
		SessionID: "00000000-0000-4000-8000-000000000042", Identity: &identitypb.Identity{Uid: "test-identity-uid"},
		StepID: "00000000-0000-4000-8000-000000000043", AttemptID: "00000000-0000-4000-8000-000000000044", AttemptNo: 1,
	}
	config := testsupport.AnthropicTestConfig()
	config.AnthropicMessages.PerTurnControlBeta = proto.Bool(true)
	config.AnthropicMessages.Compaction = &samplerconfig.AnthropicCompaction{MaxTokens: proto.Int32(1024)}
	adapter := anthropicAdapter{config: config}
	ingress := func() *samplerconfig.Connection {
		return &samplerconfig.Connection{
			Auth: testsupport.AgentplaneIngressAuth(),
			Tls:  &peertlsconfig.ClientTLS{ClientUri: proto.String(peertls.CentralSamplerURI)},
		}
	}
	for _, tc := range []struct {
		name       string
		conn       *samplerconfig.Connection
		key        string
		compaction bool
	}{
		{"direct", &samplerconfig.Connection{Auth: testsupport.AnthropicAPIKeyAuth("test-provider-key")}, "test-provider-key", false},
		{"ingress", ingress(), "", false},
		{"ingress compaction", ingress(), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			headers := make(chan http.Header, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				headers <- r.Header.Clone()
				w.WriteHeader(529)
			}))
			defer upstream.Close()
			tc.conn.BaseUrl = proto.String(upstream.URL)
			var sampler providerSampler = adapter
			wire := []byte(`{}`)
			if tc.compaction {
				context := &anthropic.Context{}
				if err := context.AppendRecords([]json.RawMessage{
					json.RawMessage(`{"role":"user","content":[{"type":"text","text":"Fixture input"}]}`),
					json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"Fixture answer"}],"stop_reason":"end_turn"}`),
				}); err != nil {
					t.Fatal(err)
				}
				conversation := &sessionstore.Conversation{Transcript: context}
				plan, err := adapter.PrepareCompaction(conversation, &sessionstore.Session{Effort: "low"}, protocol.SessionAttribution{},
					samplersettings.ToolBudgets{ForegroundYieldMS: 10, BackgroundYieldMS: 10, ViewImageBytes: 1024, PromptImageInputBytes: 1024})
				if err != nil {
					t.Fatal(err)
				}
				sampler = plan.Sampler
			}
			_, err := sampler.Sample(t.Context(), upstream.Client(), tc.conn, wire, nil, attribution, tc.compaction, protocol.ProviderHooks{})
			var failure *protocol.ProviderFailure
			if !errors.As(err, &failure) || failure.HTTPStatus != 529 {
				t.Fatalf("expected fake upstream overload, got %v", err)
			}
			got := <-headers
			if got.Get("x-api-key") != tc.key || got.Get("Authorization") != "" || got.Get("anthropic-version") != "2023-06-01" ||
				!strings.Contains(got.Get("anthropic-beta"), "per-turn-control-2026-07-01") {
				t.Fatalf("unexpected provider headers: %v", got)
			}
			if tc.key != "" {
				if got.Get(auth.DelegationMetadataKey) != "" || got.Get("x-agentplane-attempt-id") != "" {
					t.Fatalf("direct provider received delegation headers: %v", got)
				}
			} else if got.Get(auth.DelegationMetadataKey) == "" || got.Get("x-agentplane-step-id") != attribution.StepID ||
				got.Get("x-agentplane-attempt-id") != attribution.AttemptID || got.Get("x-agentplane-attempt-no") != "1" {
				t.Fatalf("delegated request missing attribution: %v", got)
			}
		})
	}
}
