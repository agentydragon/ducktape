package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/environments/testing/inventory"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	edgemigrations "github.com/agentydragon/ducktape/agentplane/mcp_edge/migrations"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/testing/delegation"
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
	policy := policyservice.NewAPIOnly(t, integrationDatabase.Clone(t), externalPolicyNamespace,
		[]string{peertls.ActionsURI, peertls.MCPEdgeURI}, map[string]string{peertls.MCPEdgeURI: "connection"}, ca)
	caller := policy.CreateIdentityAndWait(t, "delegated-caller")
	foreign := policy.CreateIdentityAndWait(t, "foreign-owner")
	policy.SeedDatabasePolicySet(t, "delegate-reads-and-create", policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
		Type: "action_auto_approve", Policy: &policyapi.ActionPolicy{
			Type: "exact_actions", Actions: map[string]policyapi.ActionNames{
				"environments": {"list", "get"}, "sessions": {"create"},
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

	actionAddress := freeTCPAddress(t)
	actions := startActionsBinary(t, ca, policy.PeerFor(peertls.ActionsURI), integrationDatabase.Clone(t), actionAddress, "",
		func(settings map[string]any, leaf peertls.Config) {
			group := func(kind, title string, tools ...string) map[string]any {
				return map[string]any{
					"title": title, "description": title + " through caller delegation", "direct_tools": tools,
					"executor": map[string]string{"kind": kind, "description": "Use the authenticated caller"},
				}
			}
			settings["action_groups"] = map[string]any{
				"environments": group("environments", "Environments", "list", "get"),
				"sessions":     group("session_dispatcher", "Sessions", "create", "submit_input", "get_session", "get_dispatch", "cancel_input", "interrupt_turn"),
				"history":      group("history", "History", "read_turns", "wait_for_turn"),
			}
			peer := func(address, uri string) map[string]any {
				return map[string]any{"target": address, "request_timeout_s": 5, "tls": map[string]string{
					"ca_file": ca.RootFile, "server_uri": uri, "cert_file": leaf.CertFile,
					"key_file": leaf.KeyFile, "client_uri": peertls.ActionsURI,
				}}
			}
			settings["environment_service"] = peer(environments, peertls.SandboxControllerURI)
			settings["session_delegation_dispatcher"] = peer(dispatcherAddress, peertls.SessionDispatcherURI)
			// The History executor requires a History address; none of these tools calls it.
			settings["session_delegation_history"] = peer(dispatcherAddress, peertls.SessionDispatcherURI)
		})
	reader := actionpb.NewActionServiceClient(dialSVID(t, actionAddress, ca, peertls.NotificationsURI, peertls.ActionsURI))
	waitActionGroupAvailable(t, actions, reader, "sessions", "create")
	edgeDB := integrationDatabase.Clone(t)
	if err := migrate.Run(t.Context(), edgeDB, edgemigrations.Up); err != nil {
		t.Fatal(err)
	}
	edgeURL, rpcAddress, _ := startEdge(t, ca, policy.PeerFor(peertls.MCPEdgeURI), edgeDB, actionAddress, upstream)
	session, _, _ := connectExternal(t, ca, edgeURL, rpcAddress, upstream, caller)
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(actions.outputText())
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), callTimeout)
	defer cancel()
	// Wait for the connection's policy watch before checking which direct tools it exposes.
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		view := callToolJSON(t, session, "get_action_policy", map[string]any{"include_fields": []string{"synced", "auto_approve_if"}})
		rules, _ := view["auto_approve_if"].([]any)
		if view["synced"] == true && len(rules) == 1 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("delegation policy was not ready: %v", view)
		case <-ticker.C:
		}
	}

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
		"sessions__cancel_input", "sessions__interrupt_turn", "history__read_turns", "history__wait_for_turn",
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

	target := map[string]string{"namespace": created.Namespace, "name": created.Name, "uid": created.Uid}
	assertForeignEnvironmentHidden(t, delegationTool(t, ctx, session, "environments__get", map[string]any{"target": target}))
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
