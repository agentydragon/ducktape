package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	operatorpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/environments/testing/inventory"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	edgemigrations "github.com/agentydragon/ducktape/agentplane/mcp_edge/migrations"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestInventoryProfileChangesVisibilityOnlyAfterOperatorApproval(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	upstream, _ := newOIDCUpstream(t)
	policy := policyservice.NewAPIOnly(t, integrationDatabase.Clone(t), externalPolicyNamespace,
		[]string{peertls.ActionsURI, peertls.MCPEdgeURI}, map[string]string{peertls.MCPEdgeURI: "connection"}, ca)
	caller := policy.CreateIdentityAndWait(t, "inventory-caller")
	foreign := policy.CreateIdentityAndWait(t, "inventory-foreign")
	callerProfile := "caller-inventory"
	const serviceProfile = "service-inventory"
	policy.SeedDatabasePolicySet(t, "inventory", policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
		Type: "action_auto_approve", Policy: &policyapi.ActionPolicy{
			Type: "exact_actions", Actions: map[string]policyapi.ActionNames{"environments": {"list"}},
			ExecutionProfileID: &callerProfile,
		},
	}}})
	policy.GrantIdentityPolicy(t, caller, "inventory")

	environments, addEnvironment := inventory.Start(t, integrationDatabase.Clone(t), externalPolicyNamespace, policy.View(), ca)
	actionAddress := freeTCPAddress(t)
	actions := startActionsBinary(t, ca, policy.PeerFor(peertls.ActionsURI), integrationDatabase.Clone(t), actionAddress, "",
		func(settings map[string]any, leaf peertls.Config) {
			settings["action_groups"] = map[string]any{"environments": map[string]any{
				"title": "Environments", "description": "Read environment inventory",
				"executor": map[string]string{"kind": "session_delegation", "description": "Read inventory with the selected authority"},
				"actions":  map[string]any{"list": map[string]any{"allowed_profiles": []string{callerProfile, serviceProfile}}},
			}}
			settings["execution_profiles"] = map[string]any{
				callerProfile:  map[string]string{"mode": "caller_identity", "description": "Read caller-owned records"},
				serviceProfile: map[string]string{"mode": "action_service", "description": "Read service inventory"},
			}
			peer := map[string]any{"target": environments, "request_timeout_s": 5, "tls": map[string]string{
				"ca_file": ca.RootFile, "server_uri": peertls.SandboxControllerURI,
				"cert_file": leaf.CertFile, "key_file": leaf.KeyFile, "client_uri": peertls.ActionsURI,
			}}
			settings["environment_service"] = peer
			// The executor requires both peers at startup, but environments/list calls neither API.
			settings["session_delegation_dispatcher"] = peer
			settings["session_delegation_history"] = peer
			settings["operator_services"] = []string{peertls.AppURI}
			settings["operator_oidc"] = map[string]string{
				"issuer": upstream.server.URL, "audience": operatorAudience, "jwks_uri": upstream.server.URL + "/jwks",
				"token_profile": "authentik",
			}
		})
	reader := actionpb.NewActionServiceClient(dialSVID(t, actionAddress, ca, peertls.NotificationsURI, peertls.ActionsURI))
	waitActionGroupAvailable(t, actions, reader, "environments", "list")
	operator := operatorpb.NewOperatorActionServiceClient(dialSVID(t, actionAddress, ca, peertls.AppURI, peertls.ActionsURI))
	edgeDB := integrationDatabase.Clone(t)
	if err := migrate.Run(t.Context(), edgeDB, edgemigrations.Up); err != nil {
		t.Fatal(err)
	}
	edgeURL, rpcAddress, _ := startEdge(t, ca, policy.PeerFor(peertls.MCPEdgeURI), edgeDB, actionAddress, upstream)
	session, _, token := connectExternal(t, ca, edgeURL, rpcAddress, upstream, caller)
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(actions.outputText())
		}
	})

	// Wait for the Actions policy watch to observe the fixture grant before submitting.
	ctx, cancel := context.WithTimeout(t.Context(), callTimeout)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		view := callToolJSON(t, session, "get_action_policy", map[string]any{"include_fields": []string{"synced", "auto_approve_if"}})
		rules, _ := view["auto_approve_if"].([]any)
		if view["synced"] == true && len(rules) == 1 {
			entry, _ := rules[0].(map[string]any)
			rule, _ := entry["policy"].(map[string]any)
			if rule["execution_profile_id"] == callerProfile {
				break
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("caller inventory policy was not ready: %v", view)
		case <-ticker.C:
		}
	}

	submit := func(profile string) string {
		t.Helper()
		receipt := callToolJSON(t, session, "request_action", map[string]any{
			"request": map[string]any{
				"idempotency_key": uuid.NewString(), "execution_profile_id": profile,
				"title":     "Read one page of Environment inventory",
				"action":    map[string]string{"group": "environments", "name": "list"},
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
	assertInventory := func(id string, want ...*identitypb.EnvironmentTarget) {
		t.Helper()
		result := callToolResult(t, session, "get_action_result", map[string]any{
			"request_id": id, "wait": map[string]any{"wait_seconds": 30, "wait_until": "terminal"},
		})
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var inventory environmentpb.ListEnvironmentsResponse
		if err := protojson.Unmarshal(data, &inventory); err != nil {
			t.Fatalf("decode inventory: %v (%s)", err, data)
		}
		if len(inventory.GetItems()) != len(want) || inventory.GetNextPageToken() != "" {
			t.Fatalf("inventory for %s: %v, want %v", id, &inventory, want)
		}
		for i, target := range want {
			if !proto.Equal(inventory.GetItems()[i].GetTarget(), target) {
				t.Fatalf("inventory item %d: %v, want %v", i, inventory.GetItems()[i], target)
			}
		}
	}
	receipt := func(id string) *actionpb.ActionRequest {
		t.Helper()
		response, err := reader.GetActionRequest(t.Context(), &actionpb.GetActionRequestRequest{RequestId: id})
		if err != nil {
			t.Fatal(err)
		}
		return response.GetActionRequest()
	}

	foreignTarget := addEnvironment("foreign", foreign.Name)
	assertInventory(submit(callerProfile))
	owned := addEnvironment("owned", caller.Name)
	id := submit(callerProfile)
	assertInventory(id, owned)
	if got := receipt(id); got.GetDecision().GetPolicy() == nil {
		t.Fatalf("caller inventory did not auto-approve: %v", got)
	}

	id = submit(serviceProfile)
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
	assertInventory(id, foreignTarget, owned)
	if got := receipt(id); got.GetDecision().GetOperator() == nil {
		t.Fatalf("service inventory did not record operator approval: %v", got)
	}
}
