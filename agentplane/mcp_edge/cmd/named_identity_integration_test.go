package main

import (
	"context"
	"testing"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/inventory"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyspec"
	"github.com/google/uuid"
)

func TestExternalNamedActionReachesActionAdmission(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	upstream, _ := newOIDCUpstream(t)
	policy := externalPolicy(t, ca)
	caller := policy.CreateIdentityAndWait(t, "test-named-caller")
	operator, err := policy.Policy().CreateIdentity(t.Context(), &policypb.CreateIdentityRequest{
		Name: "test-named-operator", Description: "Operator for the named Action test",
		OidcLogin: &resourcepb.OidcLogin{Issuer: upstream.server.URL, Subject: operatorSubject},
	})
	if err != nil {
		t.Fatal(err)
	}
	operatorUID := operator.GetIdentity().GetIdentity().GetUid()
	const group, method, profile = "environments", "ListEnvironments", "named-caller"
	policy.SeedDatabasePolicySet(t, "test-named-action-policy", &resourcepb.PolicySetSpec{
		Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: &resourcepb.ActionPolicy{
			Evaluator: &resourcepb.ActionPolicy_ExactActions{ExactActions: &resourcepb.ActionPolicy_ExactMatch{}},
			Actions:   policyspec.Actions(group, method), ExecutionProfileId: new(profile),
		}}}},
	})
	policy.GrantIdentityPolicy(t, caller, "test-named-action-policy")
	environments, _ := inventory.Start(t, integrationDatabase.Clone(t), externalPolicyNamespace, policy.View(), ca)
	actions := startActionsBinary(t, ca, policy, group, method, func(settings map[string]any, leaf peertls.Config) {
		settings["action_groups"] = map[string]any{group: map[string]any{
			"title": "Environments", "description": "Read inventory", "caller_profile_id": profile, "service_profile_id": "service",
			"executor": map[string]string{
				"executor_kind": "EXECUTOR_KIND_GRPC", "description": "Read inventory", "endpoint": "test-environments",
				"service": environmentpb.EnvironmentService_ServiceDesc.ServiceName,
			},
		}}
		settings["execution_profiles"] = map[string]any{
			profile:   map[string]any{"execution_mode": "EXECUTION_PROFILE_MODE_CALLER_IDENTITY", "description": "Named approval", "allow_named_identity": true},
			"service": map[string]any{"execution_mode": "EXECUTION_PROFILE_MODE_ACTION_SERVICE", "description": "Service inventory"},
		}
		settings["grpc_endpoints"] = map[string]any{"test-environments": actionPeer(leaf, environments, peertls.EnvironmentControllerURI)}
		settings["operator_oidc"] = map[string]string{
			"issuer": upstream.server.URL, "audience": operatorAudience, "jwks_uri": upstream.server.URL + "/jwks",
			"profile": "TOKEN_PROFILE_AUTHENTIK",
		}
	})
	session, _, _ := connectExternal(t, ca, policy, actions.address, upstream, caller)
	ctx, cancel := context.WithTimeout(t.Context(), callTimeout)
	defer cancel()
	waitForAutoApproval(t, ctx, session, profile)
	view := callToolJSON(t, session, "get_execution_profile", map[string]any{"profile_id": profile})
	if view["allow_named_identity"] != true {
		t.Fatalf("named profile is not discoverable: %v", view)
	}
	receipt := callToolJSON(t, session, "request_action", map[string]any{
		"request": map[string]any{
			"idempotency_key": uuid.NewString(), "title": "Request named test approval", "execution_profile_id": profile,
			"run_as_identity_uid": operatorUID, "action": map[string]string{"group": group, "name": method},
			"arguments": map[string]int{"limit": 10},
		},
		"respond_with": "receipt",
	})
	id, _ := receipt["id"].(string)
	if id == "" {
		t.Fatalf("no receipt: %v", receipt)
	}
	response, err := actions.reader.GetActionRequest(t.Context(), &actionpb.GetActionRequestRequest{RequestId: id})
	if err != nil {
		t.Fatal(err)
	}
	stored := response.GetActionRequest()
	if stored.GetRunAsIdentityUid() != operatorUID || stored.GetCallerIdentity().GetUid() != caller.UID ||
		stored.GetState() != actionpb.ActionState_ACTION_STATE_DECISION_PENDING || stored.GetExecution() != nil {
		t.Fatalf("unexpected admitted named Action: %v", stored)
	}
}
