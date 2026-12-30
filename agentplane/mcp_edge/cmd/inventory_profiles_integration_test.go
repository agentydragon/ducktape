package main

import (
	"context"
	"encoding/json"
	"testing"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyspec"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	operatorpb "github.com/agentydragon/ducktape/agentplane/action_service/api/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/inventory"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestInventoryProfileChangesVisibilityOnlyAfterOperatorApproval(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	upstream, _ := newOIDCUpstream(t)
	policy := externalPolicy(t, ca)
	caller := policy.CreateIdentityAndWait(t, "inventory-caller")
	foreign := policy.CreateIdentityAndWait(t, "inventory-foreign")
	callerProfile := "caller-inventory"
	const serviceProfile = "service-inventory"
	policy.SeedDatabasePolicySet(t, "inventory", &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: &resourcepb.ActionPolicy{
		Evaluator: &resourcepb.ActionPolicy_ExactActions{ExactActions: &resourcepb.ActionPolicy_ExactMatch{}}, Actions: policyspec.Actions("environments", "ListEnvironments"),
		ExecutionProfileId: &callerProfile,
	}}}}})
	policy.GrantIdentityPolicy(t, caller, "inventory")

	environments, addEnvironment := inventory.Start(t, integrationDatabase.Clone(t), externalPolicyNamespace, policy.View(), ca)
	actions := startActionsBinary(t, ca, policy, "environments", "ListEnvironments",
		func(settings map[string]any, leaf peertls.Config) {
			settings["action_groups"] = map[string]any{"environments": map[string]any{
				"title": "Environments", "description": "Read environment inventory",
				"caller_profile_id": callerProfile, "service_profile_id": serviceProfile,
				"executor": map[string]string{
					"executor_kind": "EXECUTOR_KIND_GRPC", "description": "Read inventory with the selected authority",
					"endpoint": "test-environments", "service": environmentpb.EnvironmentService_ServiceDesc.ServiceName,
				},
			}}
			settings["execution_profiles"] = map[string]any{
				callerProfile:  map[string]string{"execution_mode": "EXECUTION_PROFILE_MODE_CALLER_IDENTITY", "description": "Read caller-owned records"},
				serviceProfile: map[string]string{"execution_mode": "EXECUTION_PROFILE_MODE_ACTION_SERVICE", "description": "Read service inventory"},
			}
			settings["grpc_endpoints"] = map[string]any{"test-environments": actionPeer(leaf, environments, peertls.EnvironmentControllerURI)}
			settings["operator_services"] = []string{peertls.AppURI}
			settings["operator_oidc"] = map[string]string{
				"issuer": upstream.server.URL, "audience": operatorAudience, "jwks_uri": upstream.server.URL + "/jwks",
				"profile": "TOKEN_PROFILE_AUTHENTIK",
			}
		})
	operator := operatorpb.NewOperatorActionServiceClient(dialSVID(t, actions.address, ca, peertls.AppURI, peertls.ActionsURI))
	session, _, token := connectExternal(t, ca, policy, actions.address, upstream, caller,
		testToolPeer("environments", environments, peertls.EnvironmentControllerURI, environmentpb.EnvironmentService_ServiceDesc.ServiceName, callerProfile),
	)
	ctx, cancel := context.WithTimeout(t.Context(), callTimeout)
	defer cancel()
	waitForAutoApproval(t, ctx, session, callerProfile)
	waitForDirectTool(t, ctx, session, "environments__ListEnvironments")

	submit := func(profile string) string {
		t.Helper()
		receipt := callToolJSON(t, session, "request_action", map[string]any{
			"request": map[string]any{
				"idempotency_key": uuid.NewString(), "execution_profile_id": profile,
				"title":     "Read one page of Environment inventory",
				"action":    map[string]string{"group": "environments", "name": "ListEnvironments"},
				"arguments": map[string]int{"limit": 10},
			},
			"respond_with": "receipt",
		})
		id, _ := receipt["id"].(string)
		resolved, _ := receipt["execution_profile"].(map[string]any)
		if id == "" || resolved["id"] != profile {
			t.Fatalf("unexpected receipt for %s: %v", profile, receipt)
		}
		return id
	}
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
	receipt := func(id string) *actionpb.ActionRequest {
		t.Helper()
		response, err := actions.reader.GetActionRequest(t.Context(), &actionpb.GetActionRequestRequest{RequestId: id})
		if err != nil {
			t.Fatal(err)
		}
		return response.GetActionRequest()
	}

	foreignTarget := addEnvironment("foreign", foreign.Name)
	assertInventory(direct())
	owned := addEnvironment("owned", caller.Name)
	assertInventory(direct(), owned)

	id := submit(serviceProfile)
	pendingResult := callToolResult(t, session, "get_action_result", map[string]any{"request_id": id})
	pending, _ := pendingResult.StructuredContent.(map[string]any)
	if pending["state"] != "decision_pending" || len(pending) != 2 || pending["request_id"] != id {
		t.Fatalf("service inventory was exposed before approval: %v", pending)
	}
	current := receipt(id)
	if current.GetExecution() != nil {
		t.Fatalf("service inventory started execution before approval: %v", current)
	}
	if _, err := operator.DecideActionRequest(withOperator(t.Context(), token), &operatorpb.DecideActionRequestRequest{
		RequestId: id, Verdict: actionpb.Verdict_VERDICT_ALLOW, ExpectedVersion: current.GetVersion(), IdempotencyKey: uuid.NewString(),
	}); err != nil {
		t.Fatal(err)
	}
	assertInventory(callToolResult(t, session, "get_action_result", map[string]any{
		"request_id": id, "wait": map[string]any{"wait_seconds": 30, "wait_until": "terminal"},
	}), foreignTarget, owned)
	if got := receipt(id); got.GetDecision().GetOperator() == nil {
		t.Fatalf("service inventory did not record operator approval: %v", got)
	}
}
