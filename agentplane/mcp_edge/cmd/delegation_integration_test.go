package main

import (
	"context"
	"encoding/json"
	"testing"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/inventory"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/testing/delegation"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestExternalConnectionCannotControlAnotherIdentityEnvironment(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	upstream, _ := newOIDCUpstream(t)
	policy := externalPolicy(t, ca)
	caller := policy.CreateIdentityAndWait(t, "delegated-caller")
	foreign := policy.CreateIdentityAndWait(t, "foreign-owner")
	const callerProfile, serviceProfile = "test-caller", "test-service"
	policy.SeedDatabasePolicySet(t, "delegate-reads-and-create", &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: &resourcepb.ActionPolicy{
		Evaluator: &resourcepb.ActionPolicy_ExactActions{ExactActions: &resourcepb.ActionPolicy_ExactMatch{}}, Actions: map[string]*resourcepb.ActionNames{
			"environments": {Names: []string{"ListEnvironments", "GetEnvironment"}},
			"sessions":     {Names: []string{"CreateSession"}},
		},
		ExecutionProfileId: proto.String(callerProfile),
	}}}}})
	policy.GrantIdentityPolicy(t, caller, "delegate-reads-and-create")
	environments, addEnvironment := inventory.Start(t, integrationDatabase.Clone(t), externalPolicyNamespace, policy.View(), ca)
	created := addEnvironment("foreign", foreign.Name)
	foreignIdentity := &identitypb.Identity{Name: foreign.Name, Uid: foreign.UID}

	// Resolve the stored Environment through the real inventory service, using the fixture's
	// reader certificate. The MCP connection will use caller delegation instead.
	inventoryClient := environmentpb.NewEnvironmentServiceClient(dialSVID(t, environments, ca, peertls.ActionsURI, peertls.EnvironmentControllerURI))
	dispatcherAddress := delegation.Start(t, integrationDatabase.Clone(t), policy.View(), ca,
		delegation.Inventory{Client: inventoryClient, Target: created, Identity: foreignIdentity})
	sessionReader := dispatcherpb.NewSessionDispatcherServiceClient(dialSVID(t, dispatcherAddress, ca, peertls.AppURI, peertls.SessionDispatcherURI))

	actions := startActionsBinary(t, ca, policy, "sessions", "CreateSession",
		func(settings map[string]any, leaf peertls.Config) {
			group := func(title, endpoint, service string) map[string]any {
				return map[string]any{
					"title": title, "description": title + " through caller delegation",
					"caller_profile_id": callerProfile, "service_profile_id": serviceProfile,
					"executor": map[string]string{
						"executor_kind": "EXECUTOR_KIND_GRPC", "description": "Use the selected authority", "endpoint": endpoint, "service": service,
					},
				}
			}
			settings["execution_profiles"] = map[string]any{
				callerProfile:  map[string]string{"execution_mode": "EXECUTION_PROFILE_MODE_CALLER_IDENTITY", "description": "Use the caller's Identity"},
				serviceProfile: map[string]string{"execution_mode": "EXECUTION_PROFILE_MODE_ACTION_SERVICE", "description": "Use the Action Service"},
			}
			settings["action_groups"] = map[string]any{
				"environments": group("Environments", "test-environments", environmentpb.EnvironmentService_ServiceDesc.ServiceName),
				"sessions":     group("Sessions", "test-dispatcher", dispatcherpb.SessionDispatcherService_ServiceDesc.ServiceName),
			}
			settings["grpc_endpoints"] = map[string]any{
				"test-environments": actionPeer(leaf, environments, peertls.EnvironmentControllerURI),
				"test-dispatcher":   actionPeer(leaf, dispatcherAddress, peertls.SessionDispatcherURI),
			}
		})
	session, _, _ := connectExternal(t, ca, policy, actions.address, upstream, caller,
		testToolPeer("environments", environments, peertls.EnvironmentControllerURI, environmentpb.EnvironmentService_ServiceDesc.ServiceName, callerProfile),
		testToolPeer("sessions", dispatcherAddress, peertls.SessionDispatcherURI, dispatcherpb.SessionDispatcherService_ServiceDesc.ServiceName, callerProfile),
	)
	ctx, cancel := context.WithTimeout(t.Context(), callTimeout)
	defer cancel()
	waitForAutoApproval(t, ctx, session, callerProfile)
	waitForDirectTool(t, ctx, session, "environments__ListEnvironments")

	catalog := waitForDirectTool(t, ctx, session, "sessions__CreateSession")
	// The receiving service authorizes direct tools independently of the old caller policy.
	for _, name := range []string{
		"environments__ListEnvironments", "environments__GetEnvironment", "sessions__CreateSession",
		"sessions__SubmitInput", "sessions__GetSession", "sessions__GetDispatch", "sessions__CancelDispatch", "sessions__InterruptTurn",
	} {
		if !toolListed(catalog.Tools, name) {
			t.Fatalf("missing direct tool %q in %v", name, toolNames(catalog.Tools))
		}
	}
	definition := callToolJSON(t, session, "get_action", map[string]any{
		"group": "sessions", "name": "CreateSession", "include_fields": []string{"input_schema"},
	})
	checkSessionReferenceSchema(t, definition["input_schema"])
	for _, tool := range catalog.Tools {
		if tool.Name == "sessions__CreateSession" {
			checkSessionReferenceSchema(t, tool.InputSchema)
		}
	}

	result := delegationTool(t, ctx, session, "environments__ListEnvironments", map[string]any{"limit": 10})
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var page environmentpb.ListEnvironmentsResponse
	if result.IsError {
		t.Fatalf("caller inventory failed: %s", data)
	}
	if err := protojson.Unmarshal(data, &page); err != nil || len(page.GetItems()) != 0 || page.GetNextPageToken() != "" {
		t.Fatalf("caller inventory = %s, want empty inventory: %v", data, err)
	}

	hidden := delegationTool(t, ctx, session, "environments__GetEnvironment", map[string]any{"environment_uid": created.Uid})
	content, _ := hidden.StructuredContent.(map[string]any)
	rpcError, _ := content["rpc_error"].(map[string]any)
	if hidden.IsError || rpcError["code"] != "NOT_FOUND" {
		t.Fatalf("foreign lookup = %v, want NOT_FOUND", content)
	}
	sessionID := uuid.NewString()
	denied := delegationTool(t, ctx, session, "sessions__CreateSession", map[string]any{
		"identity": map[string]string{"uid": foreignIdentity.GetUid()}, "session_id": sessionID,
		"spec": map[string]any{"placement": map[string]any{"environment_hosted": map[string]any{"environment_uid": created.Uid, "harness": "HARNESS_CODEX"}}, "model": "test-model", "cwd": "/workspace", "reasoning_effort": "low"},
	})
	content, _ = denied.StructuredContent.(map[string]any)
	rpcError, _ = content["rpc_error"].(map[string]any)
	if denied.IsError || rpcError["code"] != "NOT_FOUND" {
		t.Fatalf("foreign create = %v, want NOT_FOUND", content)
	}
	if _, err := sessionReader.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: sessionID}); status.Code(err) != codes.NotFound {
		t.Fatalf("Session lookup after rejected create = %v, want NotFound", err)
	}
	// A trusted service can register a Session for the same exact record. This proves the
	// privileged lookup reads real Dispatcher state and the fixture resolves the foreign target.
	controlID := uuid.NewString()
	control, err := sessionReader.CreateSession(ctx, &dispatcherpb.CreateSessionRequest{
		SessionId: controlID, Identity: foreignIdentity,
		Spec: &sessionpb.SessionSpec{Model: "test-model", Cwd: "/workspace", Placement: &sessionpb.SessionPlacement{
			Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{
				EnvironmentUid: created.Uid, Harness: sessionpb.Harness_HARNESS_CODEX,
			}},
		}},
	})
	if err != nil || !proto.Equal(control.GetSession().GetIdentity(), foreignIdentity) {
		t.Fatalf("trusted Session create = %v, %v", control, err)
	}
	if _, err := sessionReader.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: controlID}); err != nil {
		t.Fatalf("trusted Session lookup: %v", err)
	}
}

func delegationTool(t *testing.T, ctx context.Context, session *mcp.ClientSession, name string, arguments map[string]any) *mcp.CallToolResult {
	t.Helper()
	for {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
		if err != nil {
			t.Fatalf("call tool %s: %v", name, err)
		}
		content, _ := result.StructuredContent.(map[string]any)
		requestID, _ := content["request_id"].(string)
		state, _ := content["state"].(string)
		if result.IsError || requestID == "" || state == "" {
			return result
		}
		name = "get_action_result"
		arguments = map[string]any{"request_id": requestID, "wait": map[string]any{"wait_seconds": 30, "wait_until": "terminal"}}
	}
}

func checkSessionReferenceSchema(t *testing.T, raw any) {
	t.Helper()
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	schema := &structpb.Struct{}
	if err := protojson.Unmarshal(data, schema); err != nil {
		t.Fatal(err)
	}
	properties := func(node *structpb.Struct) map[string]*structpb.Value {
		return node.GetFields()["properties"].GetStructValue().GetFields()
	}
	identity := properties(schema)["identity"].GetStructValue()
	fields := properties(identity)
	required := identity.GetFields()["required"].GetListValue().GetValues()
	if fields["name"] != nil || fields["uid"] == nil || len(required) != 1 || required[0].GetStringValue() != "uid" {
		t.Errorf("expected UID-only Identity, got %v", identity)
	}
	spec := properties(schema)["spec"].GetStructValue()
	placement := properties(spec)["placement"].GetStructValue()
	for _, target := range []struct{ kind, uid, legacy string }{
		{"environment_hosted", "environment_uid", "environment"},
		{"central_sampler_v1", "executor_environment_uid", "executor_environment"},
	} {
		branch := properties(placement)[target.kind].GetStructValue()
		props := properties(branch)
		if props[target.legacy] != nil || props[target.uid].GetStructValue().GetFields()["type"].GetStringValue() != "string" {
			t.Errorf("expected only a scalar %s target in %s, got %v", target.uid, target.kind, branch)
		}
	}
}
