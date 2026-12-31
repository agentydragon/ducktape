package rpc

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/actionfixture"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	"github.com/agentydragon/ducktape/agentplane/identity/operator/testissuer"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

type reflectedTestExecutor struct{ *serviceexec.Group }

func (e reflectedTestExecutor) Execute(ctx context.Context, r store.ExecutionRequest, _ *worker.Lease) (store.ExecutionOutcome, error) {
	return e.Attempt(ctx, r)
}

func TestNamedOperatorApprovalReachesPolicyAndEnvironments(t *testing.T) {
	settings, err := settingstest.Settings(`
action_groups:
  test-policy:
    title: Test policy
    description: Edit test policies
    caller_profile_id: operator
    service_profile_id: service
    executor: {executor_kind: EXECUTOR_KIND_GRPC, description: Test PolicyService, endpoint: test-policy, service: agentplane.policy.v1.PolicyService}
  test-environments:
    title: Test Environments
    description: Change test Environments
    caller_profile_id: operator
    service_profile_id: service
    executor: {executor_kind: EXECUTOR_KIND_GRPC, description: Test EnvironmentService, endpoint: test-environments, service: agentplane.environments.v1.EnvironmentService}
grpc_endpoints:
  test-policy:
    target: test-policy:8080
    request_timeout: 5s
    tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/policy-controller", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
  test-environments:
    target: test-environments:8080
    request_timeout: 5s
    tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/sandbox-controller", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
`, map[string]*actionconfig.ExecutionProfile{
		"operator": {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY), Description: new("Use named test operator"), AllowNamedIdentity: new(true)},
		"service":  {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE), Description: new("Use test service authority")},
	})
	if err != nil {
		t.Fatal(err)
	}
	configured, err := catalog.New(settings.GetActionGroups(), settings.GetExecutionProfiles())
	if err != nil {
		t.Fatal(err)
	}
	const namespace = "test-named-action-workflow"
	policy := policyservice.NewForActions(t, namespace)
	policyNS := policyNamespace{name: namespace, identities: policy}
	s := serveWithPolicy(t, configured, policyNS, policyNS.watch(t))
	ctx := t.Context()
	operator, err := policy.Policy().CreateIdentity(ctx, &policypb.CreateIdentityRequest{
		Name: "test-named-workflow-operator", Description: "test operator",
		OidcLogin: &resourcepb.OidcLogin{Issuer: s.issuer.URL, Subject: testissuer.Subject},
	})
	if err != nil {
		t.Fatal(err)
	}
	ref := operator.GetIdentity().GetIdentity()
	operatorIdentity := auth.Identity{Name: ref.GetName(), UID: ref.GetUid()}
	manager := policy.Manager()
	grant, err := manager.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{
		Name: "test-named-workflow-admin",
		Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Admin{
			Admin: &resourcepb.AdminAccess{Services: []resourcepb.AdminAccess_Service{
				resourcepb.AdminAccess_SERVICE_ENVIRONMENTS, resourcepb.AdminAccess_SERVICE_POLICY,
			}},
		}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{
		Name: "test-named-workflow-admin",
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: operatorIdentity.UID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: grant.GetPolicySet().GetIdentity().GetUid()}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	eventually.Eventually(t, "the sender's watched operator login", func() bool {
		_, found, err := s.index.OperatorForIdentity(operatorIdentity.UID)
		return err == nil && found
	})
	env := actionfixture.New(t, policy, operatorIdentity, s.otherCaller.Identity.UID)
	peer := policy.Peer()
	policyRPC, err := workloadgrpc.DialDelegated(peer.Target, callDeadline, &peer.TLS, workloadgrpc.ClientInterceptors{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = policyRPC.Close() })

	routes := make(map[string]worker.Executor)
	register := func(group string, conn grpc.ClientConnInterface, service grpc.ServiceDesc) {
		t.Helper()
		descriptor, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service.ServiceName))
		if err != nil {
			t.Fatal(err)
		}
		executor := serviceexec.NewGroup(serviceexec.Connections{Delegated: conn})
		if err := executor.AddUnaryMethods(descriptor.(protoreflect.ServiceDescriptor), callDeadline); err != nil {
			t.Fatal(err)
		}
		actions := executor.Actions()
		for name, action := range actions {
			action.AllowedProfiles = []string{"operator"}
			actions[name] = action
		}
		configured.Update(group, func(g *catalog.Group) {
			g.ObservedActions = actions
			g.Discover = func(context.Context) (map[string]catalog.ActionDefinition, error) { return actions, nil }
		})
		routes[group] = reflectedTestExecutor{executor}
	}
	register("test-policy", policyRPC, policypb.PolicyService_ServiceDesc)
	register("test-environments", env.Actions, environmentpb.EnvironmentService_ServiceDesc)
	s.workerRoutes = namedWorkflowRoutes(routes)
	policyRule, environmentRule := exactActions("test-policy", "CreatePolicySet"), exactActions("test-environments", "SuspendEnvironment")
	policyRule.GetAutoApprove().ExecutionProfileId = new("operator")
	environmentRule.GetAutoApprove().ExecutionProfileId = new("operator")
	s.bind(t, policyRule, environmentRule)
	s.runWorker(t)

	other := s.issuer.Token(t, map[string]any{"sub": "test-other-approver"})
	submit := func(group, method string, args map[string]any) *action_servicepb.ActionRequest {
		t.Helper()
		request := envelope(t, "test-workflow-"+group, group, method, args)
		request.ActingIdentityUid = &operatorIdentity.UID
		request.ExecutionProfileId = new("operator")
		request.DecidedOnly = true
		_, err := s.submitAs(t, callerCertificate, request)
		wantCode(t, "named workflow cannot take the caller's granted fast path", err, codes.PermissionDenied)
		request.DecidedOnly = false
		receipt, err := s.submitAs(t, callerCertificate, request)
		if err != nil || receipt.GetState() != pending || receipt.GetActingIdentityUid() != operatorIdentity.UID ||
			receipt.GetCallerIdentity().GetUid() != s.caller.Identity.UID {
			t.Fatalf("named workflow submission = %v, %v", receipt, err)
		}
		return receipt
	}
	decide := func(token string, receipt *action_servicepb.ActionRequest) (*action_servicepb.ActionRequest, error) {
		return s.decideAs(t, token, &operator_action_servicepb.DecideActionRequestRequest{
			RequestId: receipt.GetId(), Verdict: allow, ExpectedVersion: receipt.GetVersion(), IdempotencyKey: "test-workflow-approval-" + receipt.GetAction().GetGroup(),
		})
	}
	waitSuccess := func(receipt *action_servicepb.ActionRequest) {
		t.Helper()
		eventually.Eventually(t, "Action "+receipt.GetAction().GetName()+" succeeds", func() bool {
			reply, err := s.client.GetActionRequest(as(t, callerCertificate), &action_servicepb.GetActionRequestRequest{RequestId: receipt.GetId()})
			if err != nil {
				t.Fatal(err)
			}
			got := reply.GetActionRequest()
			switch got.GetState() {
			case action_servicepb.ActionState_ACTION_STATE_FAILED, action_servicepb.ActionState_ACTION_STATE_EXECUTION_UNKNOWN:
				t.Fatalf("execution terminated: %v", got.GetExecution())
			}
			if got.GetState() != action_servicepb.ActionState_ACTION_STATE_SUCCEEDED {
				return false
			}
			if refused := got.GetExecution().GetResult().GetStructValue().GetFields()["rpc_error"]; refused != nil {
				t.Fatalf("%s replied with an error: %v", receipt.GetAction().GetName(), refused)
			}
			return true
		})
	}
	const createdName = "test-approved-policy"
	create := submit("test-policy", "CreatePolicySet", map[string]any{
		"name": createdName, "spec": map[string]any{"grants": []any{
			map[string]any{"http": map[string]any{"hosts": []any{"test-approved.example"}}},
		}},
	})
	suspend := submit("test-environments", "SuspendEnvironment", map[string]any{"environment_uid": env.UID})
	for _, receipt := range []*action_servicepb.ActionRequest{create, suspend} {
		_, err := decide(other, receipt)
		wantCode(t, "different operator cannot approve", err, codes.PermissionDenied)
	}
	lookup := &policypb.GetPolicySetRequest{Name: createdName}
	_, err = manager.GetPolicySet(ctx, lookup)
	wantCode(t, "no PolicyService effect before correct approval", err, codes.NotFound)
	if !env.Running() {
		t.Fatal("foreign Environment suspended without correct approval")
	}
	for _, receipt := range []*action_servicepb.ActionRequest{create, suspend} {
		if _, err := decide(s.operatorToken, receipt); err != nil {
			t.Fatal(err)
		}
		waitSuccess(receipt)
	}
	if _, err := manager.GetPolicySet(ctx, lookup); err != nil {
		t.Fatalf("PolicyService never committed the approved write: %v", err)
	}
	if env.Running() {
		t.Fatal("Environments never committed the approved suspend")
	}
}

type namedWorkflowRoutes map[string]worker.Executor

func (r namedWorkflowRoutes) Route(action store.ActionIdentity) (worker.Executor, bool) {
	executor, ok := r[action.Group]
	return executor, ok
}
