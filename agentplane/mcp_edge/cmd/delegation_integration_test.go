package main

import (
	"context"
	"encoding/json"
	"testing"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyspec"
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
	policy.SeedDatabasePolicySet(t, "delegate-reads-and-create", &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{{
		Type: "action_auto_approve", Policy: &resourcepb.ActionPolicy{
			Type: "exact_actions", Actions: map[string]*structpb.ListValue{
				"environments": policyspec.ActionNames("list", "get"),
				"sessions":     policyspec.ActionNames("create"),
			},
		},
	}}})
	policy.GrantIdentityPolicy(t, caller, "delegate-reads-and-create")
	environments, addEnvironment := inventory.Start(t, integrationDatabase.Clone(t), externalPolicyNamespace, policy.View(), ca)
	created := addEnvironment("foreign", foreign.Name)
	foreignIdentity := &identitypb.Identity{Name: foreign.Name, Uid: foreign.UID}

	// Resolve the stored Environment through the real inventory service, using the fixture's
	// reader certificate. The MCP connection will use caller delegation instead.
	inventoryClient := environmentpb.NewEnvironmentServiceClient(dialSVID(t, environments, ca, peertls.ActionsURI, peertls.SandboxControllerURI))
	dispatcherAddress := delegation.Start(t, integrationDatabase.Clone(t), policy.View(), ca,
		delegation.Inventory{Client: inventoryClient, Target: created, Identity: foreignIdentity})
	sessionReader := dispatcherpb.NewSessionDispatcherClient(dialSVID(t, dispatcherAddress, ca, peertls.AppURI, peertls.SessionDispatcherURI))

	actions := startActionsBinary(t, ca, policy, "sessions", "create",
		func(settings map[string]any, leaf peertls.Config) {
			group := func(kind, title string, tools ...string) map[string]any {
				return map[string]any{
					"title": title, "description": title + " through caller delegation", "direct_tools": tools,
					"executor": map[string]string{"executor_kind": kind, "description": "Use the authenticated caller"},
				}
			}
			settings["action_groups"] = map[string]any{
				"environments": group("EXECUTOR_KIND_ENVIRONMENTS", "Environments", "list", "get"),
				"sessions":     group("EXECUTOR_KIND_SESSION_DISPATCHER", "Sessions", "create", "submit_input", "get_session", "get_dispatch", "cancel_input", "interrupt_turn"),
				"history":      group("EXECUTOR_KIND_HISTORY", "History", "list_session_turns", "wait_for_turn"),
			}
			settings["environment_service"] = actionPeer(leaf, environments, peertls.SandboxControllerURI)
			settings["session_delegation_dispatcher"] = actionPeer(leaf, dispatcherAddress, peertls.SessionDispatcherURI)
			// The History executor requires a History address; none of these tools calls it.
			settings["session_delegation_history"] = actionPeer(leaf, dispatcherAddress, peertls.SessionDispatcherURI)
		})
	session, _, _ := connectExternal(t, ca, policy, actions.address, upstream, caller)
	ctx, cancel := context.WithTimeout(t.Context(), callTimeout)
	defer cancel()
	waitForAutoApproval(t, ctx, session, "")

	catalog, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"environments__list", "environments__get", "sessions__create"} {
		if !toolListed(catalog.Tools, name) {
			t.Fatalf("missing granted tool %q in %v", name, toolNames(catalog.Tools))
		}
	}
	for _, name := range []string{
		"sessions__submit_input", "sessions__get_session", "sessions__get_dispatch",
		"sessions__cancel_input", "sessions__interrupt_turn", "history__list_session_turns", "history__wait_for_turn",
	} {
		if toolListed(catalog.Tools, name) {
			t.Fatalf("ungranted tool %q in %v", name, toolNames(catalog.Tools))
		}
	}

	result := delegationTool(t, ctx, session, "environments__list", map[string]any{"limit": 10})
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

	target := map[string]string{"name": created.Name, "uid": created.Uid}
	hidden := delegationTool(t, ctx, session, "environments__get", map[string]any{"environment_uid": created.Uid})
	content, _ := hidden.StructuredContent.(map[string]any)
	rpcError, _ := content["rpc_error"].(map[string]any)
	if hidden.IsError || rpcError["code"] != "NOT_FOUND" {
		t.Fatalf("foreign lookup = %v, want NOT_FOUND", content)
	}
	sessionID := uuid.NewString()
	assertForeignEnvironmentHidden(t, delegationTool(t, ctx, session, "sessions__create", map[string]any{
		"target": target, "session_id": sessionID,
		"spec": map[string]string{"harness": "HARNESS_CODEX", "model": "test-model", "cwd": "/workspace", "reasoning_effort": "low"},
	}))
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
				Environment: &sessionpb.ExactEnvironment{Name: created.Name, Uid: created.Uid}, Harness: sessionpb.Harness_HARNESS_CODEX,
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

func assertForeignEnvironmentHidden(t *testing.T, result *mcp.CallToolResult) {
	t.Helper()
	content, _ := result.StructuredContent.(map[string]any)
	failure, _ := content["error"].(map[string]any)
	if !result.IsError || content["state"] != "failed" || failure["kind"] != "EXECUTION_ERROR_KIND_TARGET_NOT_FOUND" {
		t.Fatalf("foreign target outcome = %v, want TARGET_NOT_FOUND", content)
	}
}
