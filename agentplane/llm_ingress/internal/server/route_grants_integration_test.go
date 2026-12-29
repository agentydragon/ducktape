package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/routeaccess"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
)

// Enforcing, a workload reaches LiteLLM only with an LLM route PolicyService grants its Identity; on a Responses
// WebSocket each `response.create` is checked the same way.
func TestEnforcedRouteGrantsFollowPolicyService(t *testing.T) {
	const (
		policyNamespace = "test-route-grant-policies"
		grantedRoute    = "test-provider/test-enforced-route"
		otherRoute      = "test-provider/test-ungranted-route"
	)
	policy := policyservice.ForTest(t, policyNamespace, peertls.SessionsURI)
	granted := workloadauthtesting.NewWorkload(t, api, policy, testNamespace, "route-granted")
	ungranted := workloadauthtesting.NewWorkload(t, api, policy, testNamespace, "route-ungranted")
	identities := policy.View()
	policy.SeedDatabasePolicySet(t, "test-routes", &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
		{Permission: &resourcepb.Grant_LlmRoute{LlmRoute: &resourcepb.LlmRouteAccess{Names: []string{grantedRoute}}}},
	}})
	policy.GrantIdentityPolicy(t, granted.Identity, "test-routes")
	grants, err := watchRouteGrants(t.Context(), policy.Policy(), policyNamespace, identities)
	if err != nil {
		t.Fatal(err)
	}
	waitForRouteGrant(t, grants, granted.Identity, grantedRoute)
	callers := policy.SVIDResolver(t, []string{testNamespace}, identities)
	enforcing := func(backendURL string) *ingressTestServer {
		c := testConfig(backendURL)
		c.settings.RouteGrants.PolicyNamespace = proto.String(policyNamespace)
		c.settings.RouteGrants.Mode = llmingressconfig.RouteGrantMode_ROUTE_GRANT_MODE_ENFORCE.Enum()
		c.settings.Websockets = &llmingressconfig.WebSockets{MaxConnections: proto.Int32(2)}
		handler, err := newIngressHandler(c, callers, identities, grants, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(handler.transport.CloseIdleConnections)
		return serveIngressTestHandler(t, handler)
	}

	t.Run("HTTP", func(t *testing.T) {
		backend := newFakeLiteLLM(t)
		server := enforcing(backend.URL)
		allowed := `{"model":"` + grantedRoute + `","input":"hi"}`
		for _, call := range []struct {
			caller workloadauthtesting.Workload
			body   string
			want   int
		}{
			{caller: granted, body: allowed, want: http.StatusOK},
			{caller: granted, body: `{"model":"` + otherRoute + `"}`, want: http.StatusForbidden},
			{caller: ungranted, body: allowed, want: http.StatusForbidden},
		} {
			response, _ := request(t, server.client(t, call.caller.URI), http.MethodPost, server.URL+"/v1/responses", call.body, http.Header{})
			if response.StatusCode != call.want {
				t.Fatalf("%s calling with %s: status %d, want %d", call.caller.Identity.Name, call.body, response.StatusCode, call.want)
			}
		}
		if forwarded := backend.snapshotRequests(); len(forwarded) != 1 || string(forwarded[0].body) != allowed {
			t.Fatalf("forwarded %v, want only the granted call", forwarded)
		}
	})

	t.Run("WebSocket", func(t *testing.T) {
		server := enforcing(newFakeResponsesSocket(t).URL)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		conn, _, err := websocket.Dial(ctx, server.URL+"/v1/responses", &websocket.DialOptions{HTTPClient: server.client(t, granted.URI)})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.CloseNow()
		allowed := `{"type":"response.create","model":"` + grantedRoute + `","input":[]}`
		if err := conn.Write(ctx, websocket.MessageText, []byte(allowed)); err != nil {
			t.Fatal(err)
		}
		if _, reply, err := conn.Read(ctx); err != nil || string(reply) != "echo:"+allowed {
			t.Fatalf("reply=%q err=%v", reply, err)
		}
		if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"response.create","model":"`+otherRoute+`"}`)); err != nil {
			t.Fatal(err)
		}
		if _, reply, err := conn.Read(ctx); err == nil {
			t.Fatalf("an ungranted route's message was relayed: %q", reply)
		}
	})
}

// waitForRouteGrant waits until view has synced and grants identity route.
func waitForRouteGrant(t *testing.T, view routeGrantView, identity auth.Identity, route string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := view.synced(ctx); err != nil {
		t.Fatal(err)
	}
	for {
		changed := view.index.Changed()
		if routeaccess.Granted(view.index, reader.Identity{UID: identity.UID}, route) {
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("route %q is never granted to %s", route, identity.Name)
		}
	}
}
