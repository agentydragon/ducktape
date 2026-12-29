package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
)

// fakeResponsesSocket stands in for LiteLLM's Responses WebSocket mode: it answers each text frame with
// the same frame prefixed by "echo:", and records every request's headers.
type fakeResponsesSocket struct {
	*httptest.Server
	mu       sync.Mutex
	requests []http.Header
}

func newFakeResponsesSocket(t *testing.T) *fakeResponsesSocket {
	t.Helper()
	fake := &fakeResponsesSocket{}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		fake.mu.Lock()
		fake.requests = append(fake.requests, request.Header.Clone())
		fake.mu.Unlock()
		if request.Header.Get("Upgrade") == "" {
			writer.WriteHeader(http.StatusOK)
			return
		}
		conn, err := websocket.Accept(writer, request, nil)
		if err != nil {
			return
		}
		for {
			kind, frame, err := conn.Read(request.Context())
			if err != nil {
				return
			}
			if err := conn.Write(request.Context(), kind, append([]byte("echo:"), frame...)); err != nil {
				return
			}
		}
	}))
	t.Cleanup(fake.Close)
	return fake
}

func (f *fakeResponsesSocket) snapshot() []http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]http.Header(nil), f.requests...)
}

// A delegating central sampler's socket and an Environment workload's (native Codex) are relayed frame by
// frame with the handshake's verified attribution, and the relay bounds open sockets.
func TestWebSocketIsRelayedWithCallerAttribution(t *testing.T) {
	backend := newFakeResponsesSocket(t)
	const policyNamespace = "test-websocket-ingress-policies"
	named := workloadauthtesting.NewWorkload(t, api, policyservice.ForTest(t, policyNamespace, peertls.SessionsURI), testNamespace, "websocket-owner")
	identities := identityViewOf(t, policyNamespace)
	callers := named.SVIDResolver(t, []string{testNamespace}, identities)
	c := testConfig(backend.URL)
	c.settings.CentralSamplerServices = []string{peertls.CentralSamplerURI}
	c.settings.Attribution.Headers = []*llmingressconfig.Field{
		claimField("x-litellm-session-id", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SESSION_ID),
		claimField("x-test-identity", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_IDENTITY),
		claimField("x-test-pod-name", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_POD_NAME),
	}
	configured, err := loadSettings(t, validSettings+forwardingSettings)
	if err != nil {
		t.Fatal(err)
	}
	c.settings.Forwarding = configured.settings.GetForwarding()
	c.settings.Websockets = &llmingressconfig.WebSockets{MaxConnections: proto.Int32(1)}
	handler, err := newIngressHandler(c, callers, identities, routeGrantView{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	// A full HTTP pool must not prevent the first socket from opening.
	for range cap(handler.pool) {
		handler.pool <- struct{}{}
	}
	server := serveIngressTestHandler(t, handler)
	sampler := server.client(t, peertls.CentralSamplerURI)
	const sessionID = "00000000-0000-4000-8000-000000000301"
	headers := delegatedHeaders(t, named.Identity, sessionProvenance(sessionID))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	t.Run("handshake naming a provider call", func(t *testing.T) {
		callHeaders := headers.Clone()
		callHeaders.Set("x-agentplane-step-id", "00000000-0000-4000-8000-000000000302")
		_, response, err := websocket.Dial(ctx, server.URL+"/v1/responses", &websocket.DialOptions{HTTPClient: sampler, HTTPHeader: callHeaders})
		if err == nil || response == nil || response.StatusCode != http.StatusBadRequest {
			t.Fatalf("err=%v response=%v", err, response)
		}
	})
	if got := len(backend.snapshot()); got != 0 {
		t.Fatalf("refused handshake reached the backend: %d requests", got)
	}

	conn, _, err := websocket.Dial(ctx, server.URL+"/v1/responses", &websocket.DialOptions{HTTPClient: sampler, HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	for _, frame := range []string{`{"type":"response.create","input":[]}`, `{"type":"response.create","previous_response_id":"resp_test"}`} {
		if err := conn.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
			t.Fatal(err)
		}
		kind, reply, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if kind != websocket.MessageText || string(reply) != "echo:"+frame {
			t.Fatalf("reply kind=%v body=%q", kind, reply)
		}
	}
	handshakes := backend.snapshot()
	if len(handshakes) != 1 {
		t.Fatalf("backend requests=%d", len(handshakes))
	}
	if got := handshakes[0]; got.Get("Authorization") != "Bearer "+testBackendKey || got.Get("x-litellm-session-id") != sessionID || got.Get(auth.DelegationMetadataKey) != "" {
		t.Fatalf("handshake headers=%v", got)
	}

	t.Run("second socket over the limit", func(t *testing.T) {
		_, response, err := websocket.Dial(ctx, server.URL+"/v1/responses", &websocket.DialOptions{HTTPClient: sampler, HTTPHeader: headers})
		if err == nil || response == nil || response.StatusCode != http.StatusBadGateway {
			t.Fatalf("err=%v response=%v", err, response)
		}
	})
	conn.CloseNow()

	t.Run("Environment workload", func(t *testing.T) {
		conn, _, err := websocket.Dial(ctx, server.URL+"/v1/responses", &websocket.DialOptions{HTTPClient: server.client(t, named.URI)})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		const frame = `{"type":"response.create","previous_response_id":"resp_test"}`
		if err := conn.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
			t.Fatal(err)
		}
		if _, reply, err := conn.Read(ctx); err != nil || string(reply) != "echo:"+frame {
			t.Fatalf("reply=%q err=%v", reply, err)
		}
		got := backend.snapshot()
		handshake := got[len(got)-1]
		if handshake.Get("Authorization") != "Bearer "+testBackendKey || handshake.Get("x-test-identity") != named.Identity.Name ||
			handshake.Get("x-test-pod-name") != named.Principal.PodName || handshake.Get("x-litellm-session-id") != "" {
			t.Fatalf("handshake headers=%v", handshake)
		}
	})
}
