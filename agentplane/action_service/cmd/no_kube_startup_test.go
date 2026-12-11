package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/migrations"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gopkg.in/yaml.v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
)

const (
	noKubePolicyNamespace   = "no-kube-actions-policy"
	noKubeWorkloadNamespace = "no-kube-actions-workloads"
	noKubeCallDeadline      = 30 * time.Second
)

var noKubeActionsDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &noKubeActionsDatabase))
}

func TestWorkloadActionApprovalFollowsBindingExpiryWithoutKubernetes(t *testing.T) {
	configtest.WithoutKubernetes(t)

	ca := peertesting.NewCA(t)
	policy := policyservice.NewAPIOnlyWithWorkloadReader(
		t, noKubeActionsDatabase.Clone(t), noKubePolicyNamespace,
		[]string{peertls.ActionsURI}, nil, ca, peertls.ActionsURI, []string{noKubeWorkloadNamespace},
	)
	identity := policy.CreateIdentityAndWait(t, "no-kube-actions-"+uuid.NewString())
	const setName, bindingName = "short-echo", "echo-workload"
	policy.SeedDatabasePolicySet(t, setName, policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
		Type: "action_auto_approve",
		Policy: &policyapi.ActionPolicy{
			Type: "argument_schema", Actions: map[string]policyapi.ActionNames{"test-mcp": {"echo"}},
			Schema: &runtime.RawExtension{Raw: []byte(`{
				"type":"object","required":["message"],"additionalProperties":false,
				"properties":{"message":{"type":"string","maxLength":200}}
			}`)},
		},
	}}})
	binding, err := policy.Manager().CreatePolicyBinding(t.Context(), &policypb.CreatePolicyBindingRequest{
		Name: bindingName, Spec: &resourcepb.PolicyBindingSpec{
			Subject:    &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: identity.Name}},
			PolicySets: []string{setName},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Workload authentication requires a live binding. Keep that grant independent of the
	// expiring rule so the same SVID can submit after losing auto-approval.
	policy.SeedDatabasePolicySet(t, "workload-access", policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
		Type: "action_auto_approve",
		Policy: &policyapi.ActionPolicy{
			Type: "exact_actions", Actions: map[string]policyapi.ActionNames{"unused": {"read"}},
		},
	}}})
	policy.GrantIdentityPolicy(t, identity, "workload-access")

	credentialID := "0123456789abcdef0123456789abcdef"
	workload := workloadid.ID{Namespace: noKubeWorkloadNamespace, Name: "actions-caller", CredentialID: credentialID}
	workloadURI, err := workload.URI()
	if err != nil {
		t.Fatal(err)
	}
	policy.RegisterWorkload(t, &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: workload.Namespace, Name: workload.Name},
		Spec: workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{
			Name: identity.Name, UID: types.UID(identity.UID),
		}}},
		Status: workloadapi.WorkloadCredentialStatus{CredentialID: credentialID, URI: workloadURI},
	})

	serving := ca.IssueWithUsage(t, peertls.ActionsURI, x509.ExtKeyUsageServerAuth)
	var echoCalls atomic.Int32
	c := defaultConfig()
	c.ActionGroups = noKubeEchoCatalog(t, &echoCalls)
	c.DatabaseURL = noKubeActionsDatabase.Clone(t)
	c.PolicyNamespace = noKubePolicyNamespace
	c.PolicyService = policy.PeerFor(peertls.ActionsURI)
	c.CallerServiceAccountNamespaces = []string{noKubeWorkloadNamespace}
	c.RPC = listener.Config{
		ListenAddress: freeTCPAddress(t),
		TLS:           &listener.TLS{CertFile: serving.CertFile, KeyFile: serving.KeyFile},
		Auth:          []*listener.SPIFFEAuth{{CAFile: ca.RootFile}},
	}

	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- run(ctx, c) }()
	var runErr error
	joined := false
	stop := func() error {
		cancel()
		if !joined {
			select {
			case runErr = <-served:
				joined = true
			case <-time.After(noKubeCallDeadline):
				runErr = errors.New("Actions did not stop after cancellation")
				joined = true
			}
		}
		return runErr
	}
	t.Cleanup(func() {
		if err := stop(); !errors.Is(err, context.Canceled) {
			t.Errorf("Actions stopped with %v during cleanup, want context cancellation", err)
		}
	})

	caller := ca.Issue(t, workloadURI)
	callerCredentials, err := caller.ClientCredentials(peertls.ActionsURI)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := grpc.NewClient(c.RPC.ListenAddress, grpc.WithTransportCredentials(callerCredentials))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })

	deadline := time.Now().Add(noKubeCallDeadline)
	for {
		select {
		case runErr = <-served:
			joined = true
			t.Fatalf("Actions exited before becoming ready: %v", runErr)
		default:
		}
		probeCtx, stopProbe := context.WithTimeout(t.Context(), time.Second)
		response, probeErr := healthpb.NewHealthClient(connection).Check(probeCtx, &healthpb.HealthCheckRequest{})
		stopProbe()
		if probeErr == nil && response.GetStatus() == healthpb.HealthCheckResponse_SERVING {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Actions did not become ready without Kubernetes: %v", probeErr)
		}
		time.Sleep(20 * time.Millisecond)
	}

	callCtx, stopCall := context.WithTimeout(t.Context(), noKubeCallDeadline)
	defer stopCall()
	policyResponse, err := action_servicepb.NewActionServiceClient(connection).GetActionPolicy(
		callCtx, &action_servicepb.GetActionPolicyRequest{},
	)
	if err != nil {
		t.Fatalf("workload-authenticated ActionService.GetActionPolicy: %v", err)
	}
	if got := policyResponse.GetActionPolicy().GetIdentity(); got.GetName() != identity.Name || got.GetUid() != identity.UID {
		t.Fatalf("the authenticated workload acted as Identity %+v, want %s/%s", got, identity.Name, identity.UID)
	}

	client := action_servicepb.NewActionServiceClient(connection)
	waitForEchoPolicy(t, callCtx, client, bindingName, true)
	marker := "echo-" + uuid.NewString()
	allowed := submitEcho(t, callCtx, client, marker)
	stream, err := client.WatchActionRequest(callCtx, &action_servicepb.WatchActionRequestRequest{RequestId: allowed.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	for {
		frame, err := stream.Recv()
		if err != nil {
			t.Fatalf("auto-approved echo did not succeed: %v (last receipt: %v)", err, allowed)
		}
		allowed = frame.GetActionRequest()
		if allowed.GetState() == action_servicepb.ActionState_ACTION_STATE_SUCCEEDED {
			break
		}
	}

	evidence := allowed.GetDecision().GetPolicy().GetEvidence()
	matched := evidence.GetMatched()
	if !slices.ContainsFunc(evidence.GetBindings(), func(b *action_servicepb.BindingEvidence) bool { return b.GetName() == bindingName }) ||
		!slices.ContainsFunc(evidence.GetPolicySets(), func(s *action_servicepb.PolicySetEvidence) bool { return s.GetName() == setName }) ||
		matched.GetPolicySet() != setName || matched.GetNamespace() != noKubePolicyNamespace ||
		matched.GetSource() != action_servicepb.PolicySource_POLICY_SOURCE_RULES || matched.GetIndex() != 0 ||
		matched.GetType() != action_servicepb.PolicyKind_POLICY_KIND_ARGUMENT_SCHEMA {
		t.Fatalf("echo was not approved by the named binding and argument rule: %v", evidence)
	}
	result, err := json.Marshal(allowed.GetExecution().GetResult().AsInterface())
	if err != nil || !strings.Contains(string(result), marker) {
		t.Fatalf("echo did not execute with its approved arguments: %s, %v", result, err)
	}
	assertEchoPending(t, submitEcho(t, callCtx, client, strings.Repeat("x", 201)))

	expiredSpec := binding.GetBinding().GetSpec()
	expiredSpec.ExpiresAt = timestamppb.New(time.Now().Add(-time.Minute))
	if _, err := policy.Manager().UpdatePolicyBinding(callCtx, &policypb.UpdatePolicyBindingRequest{
		Name: bindingName, RecordUid: binding.GetBinding().GetIdentity().GetUid(), Spec: expiredSpec,
	}); err != nil {
		t.Fatal(err)
	}
	waitForEchoPolicy(t, callCtx, client, bindingName, false)
	assertEchoPending(t, submitEcho(t, callCtx, client, marker))
	if count := echoCalls.Load(); count != 1 {
		t.Fatalf("echo calls = %d, want one approved execution", count)
	}

	foreignWorkload := workloadid.ID{Namespace: "unserved-namespace", Name: "actions-caller", CredentialID: credentialID}
	foreignURI, err := foreignWorkload.URI()
	if err != nil {
		t.Fatal(err)
	}
	foreign := ca.Issue(t, foreignURI)
	foreignCredentials, err := foreign.ClientCredentials(peertls.ActionsURI)
	if err != nil {
		t.Fatal(err)
	}
	foreignConnection, err := grpc.NewClient(c.RPC.ListenAddress, grpc.WithTransportCredentials(foreignCredentials))
	if err != nil {
		t.Fatal(err)
	}
	defer foreignConnection.Close()
	if _, err := action_servicepb.NewActionServiceClient(foreignConnection).GetActionPolicy(
		callCtx, &action_servicepb.GetActionPolicyRequest{},
	); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("out-of-scope workload call = %v, want UNAUTHENTICATED", err)
	}

	if err := stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Actions stopped with %v, want context cancellation", err)
	}
}

func freeTCPAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func noKubeEchoCatalog(t *testing.T, calls *atomic.Int32) *catalog.Catalog {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "no-kube-policy-echo"}, nil)
	type echoInput struct {
		Message string `json:"message"`
	}
	mcp.AddTool(server, &mcp.Tool{Name: "echo", Description: "Echo a message"},
		func(_ context.Context, _ *mcp.CallToolRequest, args echoInput) (*mcp.CallToolResult, any, error) {
			calls.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: args.Message}}}, nil, nil
		})
	upstream := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	t.Cleanup(upstream.Close)
	var settings catalog.Settings
	if err := yaml.Unmarshal([]byte(`
test-mcp:
  title: Echo fixture
  description: Echo messages through MCP
  executor:
    kind: mcp
    description: Loopback MCP server
    config:
      transport: streamable-http
      auth: none
      url: "`+upstream.URL+`"
`), &settings); err != nil {
		t.Fatal(err)
	}
	groups, err := catalog.New(settings, nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return groups
}

func waitForEchoPolicy(t *testing.T, ctx context.Context, client action_servicepb.ActionServiceClient, binding string, want bool) {
	t.Helper()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		response, err := client.GetActionPolicy(ctx, &action_servicepb.GetActionPolicyRequest{})
		policy := response.GetActionPolicy()
		var bound bool
		for _, rule := range policy.GetAutoApproveIf() {
			bound = bound || rule.GetBinding() == binding
		}
		groups, groupsErr := client.ListActionGroups(ctx, &action_servicepb.ListActionGroupsRequest{})
		var available bool
		for _, group := range groups.GetActionGroups() {
			available = available || group.GetKey() == "test-mcp" && group.GetAvailable()
		}
		if err == nil && groupsErr == nil && available && policy.GetSynced() && bound == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("echo policy did not reach bound=%t: policy=%v (%v), groups=%v (%v)", want, policy, err, groups, groupsErr)
		case <-ticker.C:
		}
	}
}

func submitEcho(t *testing.T, ctx context.Context, client action_servicepb.ActionServiceClient, message string) *action_servicepb.ActionRequest {
	t.Helper()
	args, err := structpb.NewStruct(map[string]any{"message": message})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := client.SubmitActionRequest(ctx, &action_servicepb.SubmitActionRequestRequest{
		IdempotencyKey: uuid.NewString(), Action: &action_servicepb.ActionIdentity{Group: "test-mcp", Name: "echo"},
		Title: "Echo a test message", Arguments: args,
	})
	if err != nil {
		t.Fatal(err)
	}
	return receipt.GetActionRequest()
}

func assertEchoPending(t *testing.T, receipt *action_servicepb.ActionRequest) {
	t.Helper()
	if receipt.GetState() != action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING ||
		receipt.GetDecision() != nil || receipt.GetExecution() != nil {
		t.Fatalf("echo should require operator approval: %v", receipt)
	}
}
