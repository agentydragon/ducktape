package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/inventory"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestInventoryRemainsCallerScopedAfterServiceProfileRetirement(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	upstream, _ := newOIDCUpstream(t)
	policy := externalPolicy(t, ca)
	caller := policy.CreateIdentityAndWait(t, "inventory-caller")
	foreign := policy.CreateIdentityAndWait(t, "inventory-foreign")
	callerProfile := "caller-inventory"

	environments, addEnvironment := inventory.Start(t, integrationDatabase.Clone(t), externalPolicyNamespace, policy.View(), ca)
	actions := startActionsBinary(t, ca, policy, "environments", "ListEnvironments",
		func(settings map[string]any, leaf peertls.Config) {
			settings["action_groups"] = map[string]any{"environments": map[string]any{
				"title": "Environments", "description": "Read environment inventory",
				"caller_profile_id": callerProfile,
				"executor": map[string]string{
					"executor_kind": "EXECUTOR_KIND_GRPC", "description": "Read inventory with the selected authority",
					"endpoint": "test-environments", "service": environmentpb.EnvironmentService_ServiceDesc.ServiceName,
				},
			}}
			settings["execution_profiles"] = map[string]any{
				callerProfile: map[string]any{"allow_named_identity": true, "execution_mode": "EXECUTION_PROFILE_MODE_CALLER_IDENTITY", "description": "Read caller-owned records"},
			}
			settings["grpc_endpoints"] = map[string]any{"test-environments": actionPeer(leaf, environments, peertls.EnvironmentControllerURI)}
			settings["operator_services"] = []string{peertls.AppURI}
			settings["operator_oidc"] = map[string]string{
				"issuer": upstream.server.URL, "audience": operatorAudience, "jwks_uri": upstream.server.URL + "/jwks",
				"profile": "TOKEN_PROFILE_AUTHENTIK",
			}
		})
	session, _, _ := connectExternal(t, ca, policy, actions.address, upstream, caller,
		testToolPeer("environments", environments, peertls.EnvironmentControllerURI, environmentpb.EnvironmentService_ServiceDesc.ServiceName),
	)
	ctx, cancel := context.WithTimeout(t.Context(), callTimeout)
	defer cancel()
	waitForDirectTool(t, ctx, session, "environments__ListEnvironments")

	direct := func() *mcp.CallToolResult {
		t.Helper()
		return callToolResult(t, session, "environments__ListEnvironments", map[string]any{"limit": 10})
	}
	assertInventory := func(result *mcp.CallToolResult, want ...*identitypb.EnvironmentTarget) {
		t.Helper()
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var inventory environmentpb.ListEnvironmentsResponse
		if err := protojson.Unmarshal(data, &inventory); err != nil {
			t.Fatalf("decode inventory: %v (%s)", err, data)
		}
		if len(inventory.GetItems()) != len(want) || inventory.GetNextPageToken() != "" {
			t.Fatalf("inventory: %v, want %v", &inventory, want)
		}
		for i, target := range want {
			if item := inventory.GetItems()[i]; item.GetName() != target.GetName() || item.GetUid() != target.GetUid() {
				t.Fatalf("inventory item %d: %v, want %v", i, inventory.GetItems()[i], target)
			}
		}
	}
	addEnvironment("foreign", foreign.Name)
	assertInventory(direct())
	owned := addEnvironment("owned", caller.Name)
	assertInventory(direct(), owned)

	waitForDirectTool(t, ctx, session, "actions__SubmitActionRequest")
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "actions__SubmitActionRequest", Arguments: map[string]any{
		"idempotency_key": "test-retired-service-profile", "execution_profile_id": "service-inventory",
		"title": "Read Environment inventory", "action": map[string]string{"group": "environments", "name": "ListEnvironments"},
		"arguments": map[string]int{"limit": 10},
	}})
	if err == nil && (result == nil || !result.IsError) {
		t.Fatalf("retired profile accepted: %v", result)
	}
	assertInventory(direct(), owned)
}
