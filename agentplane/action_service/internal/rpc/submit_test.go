package rpc

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/operator/testissuer"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyspec"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/util/wait"
)

const (
	allowed          = action_servicepb.ActionState_ACTION_STATE_ALLOWED
	testPolicyBinder = "test-binding"
)

// envelope is a submission of group/name with arguments under key.
func envelope(t *testing.T, key, group, name string, arguments map[string]any) *action_servicepb.SubmitActionRequestRequest {
	t.Helper()
	return &action_servicepb.SubmitActionRequestRequest{
		IdempotencyKey: key, Action: &action_servicepb.ActionIdentity{Group: group, Name: name},
		Arguments: structOf(t, arguments), Title: "test title for " + key,
	}
}

func (s *served) submitAs(t *testing.T, token string, request *action_servicepb.SubmitActionRequestRequest) (*action_servicepb.ActionRequest, error) {
	t.Helper()
	response, err := s.client.SubmitActionRequest(as(t, token), request)
	return response.GetActionRequest(), err
}

func actionPolicy(policy *resourcepb.ActionPolicy) *resourcepb.Grant {
	return &resourcepb.Grant{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: policy}}
}

func exactActions(group string, names ...string) *resourcepb.Grant {
	return actionPolicy(&resourcepb.ActionPolicy{Evaluator: &resourcepb.ActionPolicy_ExactActions{ExactActions: &resourcepb.ActionPolicy_ExactMatch{}}, Actions: policyspec.Actions(group, names...)})
}

// bind grants the caller the rules through one PolicySet and one PolicyBinding in the served API's policy namespace,
// and returns once the policy index resolves the binding.
func (s *served) bind(t *testing.T, rules ...*resourcepb.Grant) {
	t.Helper()
	s.namespace.identities.SeedDatabasePolicySet(t, "test-set", &resourcepb.PolicySetSpec{Grants: rules})
	subject := reader.Identity{UID: s.caller.Identity.UID}
	s.removeCallerBinding(t)
	s.namespace.identities.SeedDatabasePolicyBinding(t, testPolicyBinder, &resourcepb.PolicyBindingSpec{
		Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: subject.UID}}}, PolicySetRefs: policyspec.RequestedSets("test-set"),
	})
	if err := wait.PollUntilContextTimeout(t.Context(), 20*time.Millisecond, callDeadline, true, func(context.Context) (bool, error) {
		bindings := s.index.ResolveBindings(subject)
		return len(bindings) == 1 && len(bindings[0].PolicySets) == 1, nil
	}); err != nil {
		t.Fatalf("the policy index never resolved the binding: %v", err)
	}
}

// listByKey is the caller's requests submitted under key.
func (s *served) listByKey(t *testing.T, token, key string) []*action_servicepb.ActionRequest {
	t.Helper()
	listed, err := s.client.QueryActionRequests(as(t, token), &action_servicepb.QueryActionRequestsRequest{IdempotencyKey: &key})
	if err != nil {
		t.Fatal(err)
	}
	return listed.GetActionRequests()
}

func TestASubmissionNoPolicyDecidesWaitsForAnOperator(t *testing.T) {
	s := serve(t)
	request := envelope(t, "test-pending", "test-group", "test-action", map[string]any{"target": "test-target"})
	request.Description = new("test description")
	got, err := s.submitAs(t, callerCertificate, request)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetState() != pending || got.GetDecision() != nil || got.GetExecution() != nil || got.GetVersion() != 1 {
		t.Errorf("receipt in %v, version %d, decision %v, execution %v; want a pending request at version 1",
			got.GetState(), got.GetVersion(), got.GetDecision(), got.GetExecution())
	}
	if got.GetIdempotencyKey() != request.GetIdempotencyKey() || !proto.Equal(got.GetAction(), request.GetAction()) ||
		!proto.Equal(got.GetArguments(), request.GetArguments()) || got.GetTitle() != request.GetTitle() ||
		got.GetDescription() != request.GetDescription() ||
		got.GetCallerIdentity().GetName() != s.caller.Identity.Name || got.GetCallerIdentity().GetUid() != s.caller.Identity.UID {
		t.Errorf("receipt %v does not carry the submission %v of %v", got, request, callerAccount)
	}
	read, err := s.client.GetActionRequest(as(t, callerCertificate), &action_servicepb.GetActionRequestRequest{RequestId: got.GetId()})
	if err != nil || !proto.Equal(read.GetActionRequest(), got) {
		t.Errorf("the stored request reads %v, %v; want the receipt", read, err)
	}
}

func TestReflectedRPCRequiresExplicitServiceAuthority(t *testing.T) {
	settings, err := settingstest.Settings(`action_groups:
  sessions:
    title: Test service
    description: A reflected test service
    executor: {executor_kind: EXECUTOR_KIND_GRPC, description: Test service, endpoint: test-service, service: agentplane.thread_service.api.threads.ThreadService}
    service_profile_id: service
grpc_endpoints:
  test-service:
    target: test-service:8080
    request_timeout: 5s
    tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/threads", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
`, map[string]*actionconfig.ExecutionProfile{
		"caller":  {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY), Description: new("Uses caller authority")},
		"service": {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE), Description: new("Uses service authority")},
	})
	if err != nil {
		t.Fatal(err)
	}
	configured, err := catalog.New(settings.GetActionGroups(), settings.GetExecutionProfiles())
	if err != nil {
		t.Fatal(err)
	}
	post, err := catalog.GeneratedInput("Post a test message", "Post", false, json.RawMessage(`{"type":"object"}`), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	post.RPCMethod = "/test.Service/post"
	post.AllowedProfiles = []string{"service"}
	configured.Update("sessions", func(group *catalog.Group) {
		group.Discover = func(context.Context) (map[string]catalog.ActionDefinition, error) {
			actions := map[string]catalog.ActionDefinition{"post": post}
			configured.Update("sessions", func(g *catalog.Group) { g.ObservedActions = actions })
			return actions, nil
		}
	})
	// The fixture's own binding admits the caller and grants nothing here.
	s := serveWith(t, configured)

	effective, err := s.client.GetActionPolicy(as(t, callerCertificate), &action_servicepb.GetActionPolicyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	candidates := effective.GetActionPolicy().GetAutoApprovalCandidates()
	if slices.ContainsFunc(candidates, func(c *action_servicepb.AutoApprovalCandidate) bool {
		return c.GetGroup() == "sessions" && c.GetName() == "post"
	}) {
		t.Fatalf("retired caller candidate: %v", candidates)
	}
	request := envelope(t, "as-caller", "sessions", "post", map[string]any{})
	request.ExecutionProfileId = new("caller")
	_, err = s.submitAs(t, callerCertificate, request)
	wantCode(t, "caller profile retired", err, codes.InvalidArgument)
	request.DecidedOnly = true
	request.DirectTool = &action_servicepb.DirectToolBinding{ExecutorKind: action_servicepb.ExecutorKind_EXECUTOR_KIND_GRPC, RpcMethod: post.RPCMethod}
	_, err = s.submitAs(t, callerCertificate, request)
	wantCode(t, "legacy direct tool", err, codes.InvalidArgument)
	request.DirectTool = nil
	request.ExecutionProfileId = nil
	_, err = s.submitAs(t, callerCertificate, request)
	wantCode(t, "never infer service authority", err, codes.InvalidArgument)

	request = envelope(t, "as-service", "sessions", "post", map[string]any{})
	request.ExecutionProfileId = new("service")
	request.DecidedOnly = true
	_, err = s.submitAs(t, callerCertificate, request)
	wantCode(t, "service profile without a policy", err, codes.PermissionDenied)
}

func TestReflectedActionWorkloadCannotSelectItsOwnIdentity(t *testing.T) {
	settings, err := settingstest.Settings(`action_groups:
  sessions:
    title: Test service
    description: A reflected test service
    executor: {executor_kind: EXECUTOR_KIND_GRPC, description: Test service, endpoint: test-service, service: agentplane.thread_service.api.threads.ThreadService}
    caller_profile_id: caller
    service_profile_id: service
grpc_endpoints:
  test-service:
    target: test-service:8080
    request_timeout: 5s
    tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/threads", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
`, map[string]*actionconfig.ExecutionProfile{
		"caller":  {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY), Description: new("Uses caller authority"), AllowNamedIdentity: new(true)},
		"service": {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE), Description: new("Uses service authority")},
	})
	if err != nil {
		t.Fatal(err)
	}
	configured, err := catalog.New(settings.GetActionGroups(), settings.GetExecutionProfiles())
	if err != nil {
		t.Fatal(err)
	}
	post, err := catalog.GeneratedInput("Post a test message", "Post", false, json.RawMessage(`{"type":"object"}`), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	post.RPCMethod = "/test.Service/post"
	post.AllowedProfiles = []string{"caller", "service"}
	configured.Update("sessions", func(g *catalog.Group) {
		g.Discover = func(context.Context) (map[string]catalog.ActionDefinition, error) {
			actions := map[string]catalog.ActionDefinition{"post": post}
			configured.Update("sessions", func(g *catalog.Group) { g.ObservedActions = actions })
			return actions, nil
		}
	})
	s := serveWith(t, configured)
	grant := exactActions("sessions", "post")
	grant.GetAutoApprove().ExecutionProfileId = new("caller")
	s.bind(t, grant)
	request := envelope(t, "test-reflected-self", "sessions", "post", map[string]any{})
	request.ExecutionProfileId = new("caller")
	request.RunAsIdentityUid = &s.caller.Identity.UID
	request.DecidedOnly = true
	_, err = s.submitAs(t, callerCertificate, request)
	wantCode(t, "workload cannot use its own UID on a reflected Action", err, codes.InvalidArgument)
	if got := s.listByKey(t, callerCertificate, request.GetIdempotencyKey()); len(got) != 0 {
		t.Fatalf("refused self submission consumed its key: %v", got)
	}
	operator, err := s.namespace.identities.Policy().CreateIdentity(t.Context(), &policypb.CreateIdentityRequest{
		Name: "test-reflected-operator", Description: "test operator",
		OidcLogin: &resourcepb.OidcLogin{Issuer: s.issuer.URL, Subject: testissuer.Subject},
	})
	if err != nil {
		t.Fatal(err)
	}
	uid := operator.GetIdentity().GetIdentity().GetUid()
	eventually.Eventually(t, "the watched operator login", func() bool {
		_, found, err := s.index.OperatorForIdentity(uid)
		return err == nil && found
	})
	request.RunAsIdentityUid = &uid
	request.DecidedOnly = false
	receipt, err := s.submitAs(t, s.operatorToken, request)
	if err != nil || receipt.GetCallerIdentity().GetUid() != uid || receipt.RunAsIdentityUid != nil {
		t.Fatalf("the matching operator can submit as self: %v, %v", receipt, err)
	}
}

func TestPolicyMatchesTheResolvedProfileAndArguments(t *testing.T) {
	const serviceDescription = "Use service\x00authority."
	settings, err := settingstest.ActionGroups(`
sessions:
  title: Session controls
  description: Queued Session changes
  executor: {executor_kind: EXECUTOR_KIND_MCP, description: Test executor}
`, map[string]*actionconfig.ExecutionProfile{
		"caller":  {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY), Description: new("Use the submitting Identity.")},
		"service": {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE), Description: new(serviceDescription)},
	})
	if err != nil {
		t.Fatal(err)
	}
	configured, err := catalog.New(settings.GetActionGroups(), settings.GetExecutionProfiles())
	if err != nil {
		t.Fatal(err)
	}
	offerTool(t, configured, "sessions", "change", "Choose an authority", "{}")
	offerTool(t, configured, "sessions", "single", "Use the configured authority", "{}")
	// Simulate an executor offering both a selectable and an implicit profile.
	configured.Update("sessions", func(group *catalog.Group) {
		for name, ids := range map[string][]string{"change": {"caller", "service"}, "single": {"caller"}} {
			action := group.Actions[name]
			action.AllowedProfiles = ids
			group.Actions[name] = action
		}
	})
	s := serveWith(t, configured)
	callerRule := exactActions("sessions", "change", "single")
	callerRule.GetAutoApprove().ExecutionProfileId = new("caller")
	serviceRule := &resourcepb.Grant{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: &resourcepb.ActionPolicy{
		Actions:            policyspec.Actions("sessions", "change"),
		ExecutionProfileId: new("service"),
		Evaluator:          &resourcepb.ActionPolicy_ArgumentSchema{ArgumentSchema: policyspec.Object(`{"properties":{"target":{"const":"reviewed"}},"required":["target"]}`)},
	}}}
	s.bind(t, exactActions("sessions", "change"), callerRule, serviceRule)

	effective, err := s.client.GetActionPolicy(as(t, callerCertificate), &action_servicepb.GetActionPolicyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rules := effective.GetActionPolicy().GetAutoApproveIf()
	if len(rules) != 3 || rules[0].GetPolicy().ExecutionProfileId != nil || rules[1].GetPolicy().GetExecutionProfileId() != "caller" || rules[2].GetPolicy().GetExecutionProfileId() != "service" {
		t.Fatalf("effective rules lost their profile selectors: %v", rules)
	}
	request := envelope(t, "profile", "sessions", "change", map[string]any{})
	_, err = s.submitAs(t, callerCertificate, request)
	wantCode(t, "ambiguous profile", err, codes.InvalidArgument)
	request.ExecutionProfileId = new("other")
	_, err = s.submitAs(t, callerCertificate, request)
	wantCode(t, "disallowed profile", err, codes.InvalidArgument)
	request.ExecutionProfileId = new("service")
	request.DecidedOnly = true
	_, err = s.submitAs(t, callerCertificate, request)
	wantCode(t, "service profile with unmatched arguments", err, codes.PermissionDenied)
	request.DecidedOnly = false
	got, err := s.submitAs(t, callerCertificate, request)
	profile := got.GetExecutionProfile()
	if err != nil || got.GetState() != pending ||
		profile.GetMode() != action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE ||
		profile.GetDescription() != serviceDescription {
		t.Fatalf("service profile submission = %v, %v", got, err)
	}
	discovered, err := s.client.GetExecutionProfile(as(t, callerCertificate), &action_servicepb.GetExecutionProfileRequest{ProfileId: "service"})
	if err != nil || !proto.Equal(discovered.GetExecutionProfile(), profile) {
		t.Fatalf("discovered profile = %v, %v, want %v", discovered, err, profile)
	}
	read, err := s.client.GetActionRequest(as(t, callerCertificate), &action_servicepb.GetActionRequestRequest{RequestId: got.GetId()})
	if err != nil || !proto.Equal(read.GetActionRequest().GetExecutionProfile(), profile) {
		t.Fatalf("stored profile = %v, %v", read, err)
	}
	service, err := s.submitAs(t, callerCertificate, &action_servicepb.SubmitActionRequestRequest{
		IdempotencyKey: "reviewed-service", Action: request.Action, Title: request.Title, ExecutionProfileId: new("service"),
		Arguments: structOf(t, map[string]any{"target": "reviewed"}), DecidedOnly: true,
	})
	if err != nil || service.GetState() != allowed || service.GetExecutionProfile().GetId() != "service" {
		t.Fatalf("service profile with matching rule = %v, %v", service, err)
	}
	request.IdempotencyKey = "caller-profile"
	request.ExecutionProfileId = new("caller")
	got, err = s.submitAs(t, callerCertificate, request)
	if err != nil || got.GetState() != allowed || got.GetExecutionProfile().GetId() != "caller" {
		t.Fatalf("caller profile submission = %v, %v", got, err)
	}
	stale := envelope(t, "stale-unprofiled-tool", "sessions", "single", map[string]any{})
	stale.RequireUnprofiled = true
	_, err = s.submitAs(t, callerCertificate, stale)
	wantCode(t, "a direct tool discovered before its Action acquired a profile", err, codes.InvalidArgument)
	implicit, err := s.submitAs(t, callerCertificate, envelope(t, "sole-profile", "sessions", "single", map[string]any{}))
	if err != nil || implicit.GetState() != allowed || implicit.GetExecutionProfile().GetId() != "caller" {
		t.Fatalf("single profile submission = %v, %v", implicit, err)
	}
}

func TestNamedIdentityActionsNeedTheMatchingOperatorEvenWithAutoApproval(t *testing.T) {
	settings, err := settingstest.ActionGroups(`
sessions:
  title: Session controls
  description: Queued Session changes
  executor: {executor_kind: EXECUTOR_KIND_MCP, description: Test executor}
`, map[string]*actionconfig.ExecutionProfile{
		"caller":  {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY), Description: new("Use Identity authority"), AllowNamedIdentity: new(true)},
		"service": {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE), Description: new("Use service authority")},
	})
	if err != nil {
		t.Fatal(err)
	}
	configured, err := catalog.New(settings.GetActionGroups(), settings.GetExecutionProfiles())
	if err != nil {
		t.Fatal(err)
	}
	offerTool(t, configured, "sessions", "change", "Choose an authority", "{}")
	configured.Update("sessions", func(group *catalog.Group) {
		action := group.Actions["change"]
		action.AllowedProfiles = []string{"caller", "service"}
		group.Actions["change"] = action
	})
	s := serveWith(t, configured)
	s.bind(t, exactActions("sessions", "change"))
	policy := s.namespace.identities
	minted, err := policy.Policy().CreateIdentity(t.Context(), &policypb.CreateIdentityRequest{
		Name: "test-named-operator", Description: "test operator",
		OidcLogin: &resourcepb.OidcLogin{Issuer: s.issuer.URL, Subject: testissuer.Subject},
	})
	if err != nil {
		t.Fatal(err)
	}
	uid := minted.GetIdentity().GetIdentity().GetUid()
	eventually.Eventually(t, "the watched operator login", func() bool {
		_, found, err := s.index.OperatorForIdentity(uid)
		return err == nil && found
	})
	// An Action argument named for the Environment's own Identity is not the approval principal.
	targetUID := s.otherCaller.Identity.UID
	wire, err := json.Marshal(map[string]any{
		"idempotency_key": "test-named", "action": map[string]string{"group": "sessions", "name": "change"},
		"title": "test named approval", "run_as_identity_uid": uid,
		"arguments": map[string]string{"acting_identity_uid": targetUID},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := new(action_servicepb.SubmitActionRequestRequest)
	if err := protojson.Unmarshal(wire, request); err != nil {
		t.Fatal(err)
	}
	request.ExecutionProfileId = new("service")
	_, err = s.submitAs(t, callerCertificate, request)
	wantCode(t, "service profile with a named Identity", err, codes.InvalidArgument)
	request.ExecutionProfileId = new("caller")
	request.DecidedOnly = true
	_, err = s.submitAs(t, callerCertificate, request)
	wantCode(t, "decided-only with a different Identity", err, codes.PermissionDenied)
	if got := s.listByKey(t, callerCertificate, request.GetIdempotencyKey()); len(got) != 0 {
		t.Fatalf("refused submission consumed its key: %v", got)
	}
	request.DecidedOnly = false
	received, err := s.submitAs(t, callerCertificate, request)
	if err != nil || received.GetState() != pending || received.GetRunAsIdentityUid() != uid || received.GetCallerIdentity().GetUid() != s.caller.Identity.UID {
		t.Fatalf("named submission: %v, %v", received, err)
	}
	decision := &operator_action_servicepb.DecideActionRequestRequest{
		RequestId: received.GetId(), Verdict: allow, ExpectedVersion: received.GetVersion(), IdempotencyKey: "test-named-decision",
	}
	wrong := s.issuer.Token(t, map[string]any{"sub": "test-other-operator"})
	_, err = s.decideAs(t, wrong, decision)
	wantCode(t, "approval by a different operator", err, codes.PermissionDenied)
	approved, err := s.decideAs(t, s.operatorToken, decision)
	if err != nil || approved.GetState() != allowed {
		t.Fatalf("matching operator approval: %v, %v", approved, err)
	}
	if got := received.GetArguments().GetFields()["acting_identity_uid"].GetStringValue(); got != targetUID || got == received.GetRunAsIdentityUid() {
		t.Fatalf("the stored Action argument is %q and the approval principal is %q", got, received.GetRunAsIdentityUid())
	}
	requestID := uuid.MustParse(received.GetId())
	claim, err := s.store.ClaimExecution(t.Context(), requestID, "test-executor", time.Minute, func(action store.ActionIdentity) bool { return true })
	if err != nil || claim == nil {
		t.Fatalf("claim approved execution: %v, %v", claim, err)
	}
	payload, err := s.store.MarkRunning(t.Context(), requestID)
	if err != nil || payload.RunAsIdentityUID == nil || *payload.RunAsIdentityUID != uid {
		t.Fatalf("worker execution payload = %+v, %v", payload, err)
	}
	request.IdempotencyKey = "test-named-denial"
	second, err := s.submitAs(t, callerCertificate, request)
	if err != nil {
		t.Fatal(err)
	}
	decision.RequestId, decision.ExpectedVersion, decision.Verdict, decision.IdempotencyKey = second.GetId(), second.GetVersion(), deny, "test-named-denial"
	if denied, err := s.decideAs(t, wrong, decision); err != nil || denied.GetState() != action_servicepb.ActionState_ACTION_STATE_DENIED {
		t.Fatalf("another operator can deny: %v, %v", denied, err)
	}
	request.IdempotencyKey = "test-operator-self"
	// The test database can omit the old column after the new code is deployed.
	if _, err := s.db.ExecContext(t.Context(), "ALTER TABLE action_request DROP COLUMN acting_identity_uid"); err != nil {
		t.Fatal(err)
	}
	read, err := s.client.GetActionRequest(as(t, callerCertificate), &action_servicepb.GetActionRequestRequest{RequestId: received.GetId()})
	if err != nil || read.GetActionRequest().GetRunAsIdentityUid() != uid {
		t.Fatalf("named receipt after dropping the old column: %v, %v", read, err)
	}
	request.RunAsIdentityUid = nil
	self, err := s.submitAs(t, s.operatorToken, request)
	if err != nil || self.GetCallerIdentity().GetUid() != uid || self.RunAsIdentityUid != nil {
		t.Fatalf("operator's default Identity: %v, %v", self, err)
	}
}

func TestASubmissionAPolicyAllowsArrivesAllowedWithTheObjectsItWasDecidedOn(t *testing.T) {
	s := serve(t)
	s.bind(t, exactActions("test-group", "test-action"))

	got, err := s.submitAs(t, callerCertificate, envelope(t, "test-allowed", "test-group", "test-action", map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	decision := got.GetDecision()
	if got.GetState() != allowed || decision.GetVerdict() != action_servicepb.Verdict_VERDICT_ALLOW ||
		decision.GetPolicy().GetReasonCode() != action_servicepb.PolicyDecision_REASON_CODE_AUTO_APPROVE ||
		got.GetExecution().GetState() != action_servicepb.ExecutionState_EXECUTION_STATE_PENDING_DISPATCH {
		t.Errorf("receipt in %v, decision %v, execution %v; want allowed by the policy, awaiting dispatch",
			got.GetState(), decision, got.GetExecution())
	}
	evidence := decision.GetPolicy().GetEvidence()
	set := s.namespace.identities.DatabasePolicySet(t, "test-set")
	want := &action_servicepb.PolicyEvidence{
		// The binding as the index held it; the stored policy may have changed since.
		Bindings:   []*action_servicepb.BindingEvidence{{Namespace: s.policy, Name: testPolicyBinder, ResourceVersion: evidence.GetBindings()[0].GetResourceVersion()}},
		PolicySets: []*action_servicepb.PolicySetEvidence{{Namespace: s.policy, Name: "test-set", Generation: set.Generation}},
		Matched: &action_servicepb.MatchedPolicy{
			Namespace: s.policy, PolicySet: "test-set", Source: action_servicepb.PolicySource_POLICY_SOURCE_RULES,
			Index: 0, Type: action_servicepb.PolicyKind_POLICY_KIND_EXACT_ACTIONS,
		},
	}
	if !proto.Equal(evidence, want) || evidence.GetBindings()[0].GetResourceVersion() == "" {
		t.Errorf("evidence %v, want %v", evidence, want)
	}

	// An Action the policy does not list, and a caller no binding names, wait for an operator.
	other, err := s.submitAs(t, callerCertificate, envelope(t, "test-other", "test-group", "test-other-action", map[string]any{}))
	if err != nil || other.GetState() != pending {
		t.Errorf("an Action no policy lists: %v, %v", other.GetState(), err)
	}
	unbound, err := s.submitAs(t, otherCertificate, envelope(t, "test-unbound", "test-group", "test-action", map[string]any{}))
	if err != nil || unbound.GetState() != pending {
		t.Errorf("a caller no binding names: %v, %v", unbound.GetState(), err)
	}
}

func TestAPublicRepositoryPolicyAllowsOnlyWhatGitHubConfirmsPublic(t *testing.T) {
	s := serve(t)
	s.bind(t, actionPolicy(&resourcepb.ActionPolicy{
		Evaluator: &resourcepb.ActionPolicy_GithubPublicRepository{GithubPublicRepository: &resourcepb.ActionPolicy_GitHubPublicRepository{}}, Actions: policyspec.Actions("test-github", "get_file_contents"),
	}))
	submit := func(key, owner, repository string) *action_servicepb.ActionRequest {
		t.Helper()
		got, err := s.submitAs(t, callerCertificate, envelope(t, key, "test-github", "get_file_contents", map[string]any{"owner": owner, "repo": repository}))
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		return got
	}

	public := submit("test-public", publicOwner, publicRepository)
	want := &action_servicepb.MatchedRepository{Owner: publicOwner, Repository: publicRepository, ConfirmedPublic: true}
	if matched := public.GetDecision().GetPolicy().GetEvidence().GetMatched(); public.GetState() != allowed ||
		matched.GetType() != action_servicepb.PolicyKind_POLICY_KIND_GITHUB_PUBLIC_REPOSITORY || !proto.Equal(matched.GetRepository(), want) {
		t.Errorf("a public repository: %v, matched %v", public.GetState(), matched)
	}
	// GitHub answers 404 for a private repository as for a missing one; a lookup that fails confirms nothing, and
	// never denies.
	for key, owner := range map[string]string{"test-private": "test-private-owner", "test-lookup-failed": failingOwner} {
		if got := submit(key, owner, "test-repo"); got.GetState() != pending || got.GetDecision() != nil {
			t.Errorf("%s: %v, decision %v; want it pending", key, got.GetState(), got.GetDecision())
		}
	}
}

func TestADecidedOnlySubmissionNoPolicyDecidesIsRefusedAndStoresNothing(t *testing.T) {
	s := serve(t)
	s.bind(t, exactActions("test-group", "test-action"))
	undecided := envelope(t, "test-undecided", "test-group", "test-other-action", map[string]any{})
	undecided.DecidedOnly = true
	_, err := s.submitAs(t, callerCertificate, undecided)
	wantCode(t, "a decided-only submission no policy decides", err, codes.PermissionDenied)
	if listed := s.listByKey(t, callerCertificate, undecided.GetIdempotencyKey()); len(listed) != 0 {
		t.Errorf("stored %v", listed)
	}
	// The key stays unused.
	undecided.DecidedOnly = false
	if got, err := s.submitAs(t, callerCertificate, undecided); err != nil || got.GetState() != pending {
		t.Errorf("the key once refused: %v, %v", got.GetState(), err)
	}

	decided := envelope(t, "test-decided", "test-group", "test-action", map[string]any{})
	decided.DecidedOnly = true
	if got, err := s.submitAs(t, callerCertificate, decided); err != nil || got.GetState() != allowed {
		t.Errorf("a decided-only submission a policy decides: %v, %v", got.GetState(), err)
	}
}

func TestUnvalidatedToolStillEnforcesArgumentPolicy(t *testing.T) {
	groups := submissionCatalog(t)
	groups.Update("test-broken", func(group *catalog.Group) {
		definition := group.Actions["test-action"]
		definition.InputSchemaValidation = &action_servicepb.InputSchemaValidation{Status: action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED, Reason: action_servicepb.InputSchemaValidationReason_INPUT_SCHEMA_VALIDATION_REASON_SCHEMA_COMPILE_FAILED}
		group.Actions = map[string]catalog.ActionDefinition{"test-action": definition}
	})
	s := serveWith(t, groups)
	inspected, err := s.client.GetAction(as(t, callerCertificate), &action_servicepb.GetActionRequest{GroupKey: "test-broken", ActionKey: "test-action"})
	if err != nil || inspected.GetAction().GetInputSchemaValidation().GetStatus() != action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED ||
		inspected.GetAction().GetInputSchemaValidation().GetReason() != action_servicepb.InputSchemaValidationReason_INPUT_SCHEMA_VALIDATION_REASON_SCHEMA_COMPILE_FAILED {
		t.Fatalf("unvalidated Action status = %v, %v", inspected, err)
	}
	s.bind(t, actionPolicy(&resourcepb.ActionPolicy{
		Actions:   policyspec.Actions("test-broken", "test-action"),
		Evaluator: &resourcepb.ActionPolicy_ArgumentSchema{ArgumentSchema: policyspec.Object(`{"type":"object","properties":{"safe":{"const":true}},"required":["safe"]}`)},
	}))
	denied := envelope(t, "test-unvalidated-denied", "test-broken", "test-action", map[string]any{"safe": false})
	denied.DecidedOnly = true
	_, err = s.submitAs(t, callerCertificate, denied)
	wantCode(t, "an unvalidated tool that does not match its policy", err, codes.PermissionDenied)
	allowedRequest := envelope(t, "test-unvalidated-allowed", "test-broken", "test-action", map[string]any{"safe": true})
	allowedRequest.DecidedOnly = true
	got, err := s.submitAs(t, callerCertificate, allowedRequest)
	if err != nil || got.GetState() != allowed {
		t.Errorf("unvalidated tool with matching policy: %v, %v", got, err)
	}
}

func TestASubmissionIsRefusedBeforeAnythingIsStored(t *testing.T) {
	s := serve(t)
	const key = "test-refused"
	changed := func(change func(*action_servicepb.SubmitActionRequestRequest)) *action_servicepb.SubmitActionRequestRequest {
		request := envelope(t, key, "test-group", "test-action", map[string]any{"target": "test-target"})
		change(request)
		return request
	}
	action := func(group, name string) func(*action_servicepb.SubmitActionRequestRequest) {
		return func(r *action_servicepb.SubmitActionRequestRequest) {
			r.Action = &action_servicepb.ActionIdentity{Group: group, Name: name}
		}
	}
	arguments := func(fields map[string]any) func(*action_servicepb.SubmitActionRequestRequest) {
		return func(r *action_servicepb.SubmitActionRequestRequest) { r.Arguments = structOf(t, fields) }
	}
	for name, tc := range map[string]struct {
		request *action_servicepb.SubmitActionRequestRequest
		code    codes.Code
	}{
		"an unknown group":                  {changed(action("test-unknown", "test-action")), codes.InvalidArgument},
		"an unknown Action":                 {changed(action("test-group", "test-unknown")), codes.InvalidArgument},
		"an Action no Executor runs":        {changed(action("test-unbound", "test-action")), codes.InvalidArgument},
		"an Action of an unavailable group": {changed(action("test-offline", "test-action")), codes.Unavailable},
		"an argument of the wrong type":     {changed(arguments(map[string]any{"target": 5})), codes.InvalidArgument},
		"an argument the schema refuses":    {changed(arguments(map[string]any{"target": strings.Repeat("t", 21)})), codes.InvalidArgument},
		"an argument the schema lacks":      {changed(arguments(map[string]any{"extra": true})), codes.InvalidArgument},
		"no arguments":                      {changed(func(r *action_servicepb.SubmitActionRequestRequest) { r.Arguments = nil }), codes.InvalidArgument},
		"no idempotency key":                {changed(func(r *action_servicepb.SubmitActionRequestRequest) { r.IdempotencyKey = "" }), codes.InvalidArgument},
		"no title":                          {changed(func(r *action_servicepb.SubmitActionRequestRequest) { r.Title = "" }), codes.InvalidArgument},
		"a title over 60 characters": {
			changed(func(r *action_servicepb.SubmitActionRequestRequest) { r.Title = strings.Repeat("t", 61) }), codes.InvalidArgument,
		},
		"a description over 250 characters": {
			changed(func(r *action_servicepb.SubmitActionRequestRequest) { r.Description = new(strings.Repeat("d", 251)) }), codes.InvalidArgument,
		},
		"a group that is not a key":           {changed(action("Test-group", "test-action")), codes.InvalidArgument},
		"no Action":                           {changed(func(r *action_servicepb.SubmitActionRequestRequest) { r.Action = nil }), codes.InvalidArgument},
		"an input schema that cannot be used": {changed(action("test-broken", "test-action")), codes.Internal},
	} {
		_, err := s.submitAs(t, callerCertificate, tc.request)
		wantCode(t, name, err, tc.code)
	}
	if listed, err := s.client.QueryActionRequests(as(t, callerCertificate), &action_servicepb.QueryActionRequestsRequest{}); err != nil || len(listed.GetActionRequests()) != 0 {
		t.Errorf("stored %v, %v", listed, err)
	}
	// No refusal spent the key.
	if _, err := s.submitAs(t, callerCertificate, changed(func(*action_servicepb.SubmitActionRequestRequest) {})); err != nil {
		t.Errorf("the key after the refusals: %v", err)
	}
}

func TestOnlyAnAdmittedWorkloadIdentitySubmits(t *testing.T) {
	s := serve(t)
	request := envelope(t, "test-submitter", "test-group", "test-action", map[string]any{})
	for name, tc := range map[string]struct {
		token string
		code  codes.Code
	}{
		"an operator":         {s.operatorToken, codes.PermissionDenied},
		"a service reader":    {readerCertificate, codes.PermissionDenied},
		"a Kubernetes bearer": {validKubernetesToken, codes.Unauthenticated},
	} {
		_, err := s.submitAs(t, tc.token, request)
		wantCode(t, name, err, tc.code)
	}
	if _, err := s.client.SubmitActionRequest(t.Context(), request); err == nil {
		t.Error("a submission without a bearer was accepted")
	}
	listed, err := s.client.QueryActionRequests(as(t, s.operatorToken), &action_servicepb.QueryActionRequestsRequest{})
	if err != nil || len(listed.GetActionRequests()) != 0 {
		t.Errorf("stored %v, %v", listed, err)
	}
}

func TestAnIdempotencyKeyIsAcceptedOncePerAccountAndRecoversTheRequest(t *testing.T) {
	s := serve(t)
	first, err := s.submitAs(t, callerCertificate, envelope(t, "test-key", "test-group", "test-action", map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	// Whatever else the repeat says.
	_, err = s.submitAs(t, callerCertificate, envelope(t, "test-key", "test-group", "test-other-action", map[string]any{"other": true}))
	wantCode(t, "the key again", err, codes.AlreadyExists)
	if listed := s.listByKey(t, callerCertificate, "test-key"); len(listed) != 1 || !proto.Equal(listed[0], first) {
		t.Errorf("recovered %v, want the first receipt %v", listed, first)
	}
	if got, err := s.submitAs(t, otherCertificate, envelope(t, "test-key", "test-group", "test-action", map[string]any{})); err != nil || got.GetId() == first.GetId() {
		t.Errorf("another account's submission under the key: %v, %v", got, err)
	}
}

func TestASubmittedRequestIsWatchedUntilItFinishesOrTheClientsDeadline(t *testing.T) {
	s := serve(t)
	s.runWorker(t)
	s.bind(t, exactActions("test-group", "test-action"))
	ran, err := s.submitAs(t, callerCertificate, envelope(t, "test-runs", "test-group", "test-action", map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	watch, err := s.client.WatchActionRequest(as(t, callerCertificate), &action_servicepb.WatchActionRequestRequest{RequestId: ran.GetId()})
	if err != nil {
		t.Fatal(err)
	}
	var last *action_servicepb.ActionRequest
	for {
		frame, err := watch.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		last = frame.GetActionRequest()
	}
	want := structpb.NewStructValue(structOf(t, map[string]any{"test": "result"}))
	if last.GetState() != action_servicepb.ActionState_ACTION_STATE_SUCCEEDED || !proto.Equal(last.GetExecution().GetResult(), want) {
		t.Errorf("the watch ended at %v, result %v", last.GetState(), last.GetExecution().GetResult())
	}

	waiting, err := s.submitAs(t, callerCertificate, envelope(t, "test-waits", "test-group", "test-other-action", map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	pendingWatch, err := s.client.WatchActionRequest(grpcmethods.Caller(ctx, callerCertificate),
		&action_servicepb.WatchActionRequestRequest{RequestId: waiting.GetId(), Until: action_servicepb.WatchUntil_WATCH_UNTIL_DECISION})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := pendingWatch.Recv(); err != nil || frame.GetActionRequest().GetState() != pending {
		t.Errorf("first frame %v, %v; want the pending receipt", frame, err)
	}
	grpcstream.WantEnd(t, "a watch past the client's deadline", pendingWatch, codes.DeadlineExceeded)
}

func TestNativeActionServiceSubmits(t *testing.T) {
	s := serve(t)
	request := envelope(t, "test-native", "test-group", "test-action", map[string]any{"target": "test-target"})
	request.Title = "test title"
	submitted, err := s.client.SubmitActionRequest(as(t, callerCertificate), request)
	if err != nil || submitted.GetActionRequest().GetState() != pending {
		t.Fatalf("submission: %v, %v", submitted, err)
	}
	read, err := s.client.GetActionRequest(as(t, callerCertificate), &action_servicepb.GetActionRequestRequest{RequestId: submitted.GetActionRequest().GetId()})
	if err != nil || !proto.Equal(read.GetActionRequest(), submitted.GetActionRequest()) {
		t.Errorf("the stored request %v, %v differs from the submission receipt", read, err)
	}
	for name, tc := range map[string]struct {
		token   string
		request *action_servicepb.SubmitActionRequestRequest
		code    codes.Code
	}{
		"the key again": {callerCertificate, request, codes.AlreadyExists},
		"arguments the schema refuses": {
			callerCertificate,
			envelope(t, "test-native-invalid", "test-group", "test-action", map[string]any{"unexpected": "test"}), codes.InvalidArgument,
		},
		"an operator":         {s.operatorToken, envelope(t, "test-native-operator", "test-group", "test-action", map[string]any{"target": "test"}), codes.PermissionDenied},
		"a Kubernetes bearer": {validKubernetesToken, envelope(t, "test-native-kubernetes", "test-group", "test-action", map[string]any{"target": "test"}), codes.Unauthenticated},
		"an empty submission": {callerCertificate, &action_servicepb.SubmitActionRequestRequest{}, codes.InvalidArgument},
	} {
		_, err := s.client.SubmitActionRequest(as(t, tc.token), tc.request)
		wantCode(t, name, err, tc.code)
	}
}

// A schema evaluation timeout is a service failure, not a claim that the caller supplied invalid input.
func TestSubmitReportsPatternEvaluationFailureAsUnavailable(t *testing.T) {
	groups := newCatalog(t, `{"test-group":{"title":"t","description":"d","executor":{"executor_kind":"EXECUTOR_KIND_MCP","description":"e"}}}`)
	offerTool(t, groups, "test-group", "test-action", "d", `{"type":"object","properties":{"value":{"not":{"pattern":"^(?=a)(a+)+$"}}}}`)
	s := serveWith(t, groups)
	request := envelope(t, "test-pattern-timeout", "test-group", "test-action", map[string]any{"value": strings.Repeat("a", 96) + "!"})
	_, err := s.submitAs(t, callerCertificate, request)
	wantCode(t, "a schema evaluation timeout", err, codes.Unavailable)
	if got := s.listByKey(t, callerCertificate, request.GetIdempotencyKey()); len(got) != 0 {
		t.Errorf("stored request after validation failure: %v", got)
	}
}

// A failed first policy must not fall through to an otherwise approving later rule.
func TestPolicyEvaluationFailureStopsLaterAutoApproval(t *testing.T) {
	groups := newCatalog(t, `{"test-group":{"title":"t","description":"d","executor":{"executor_kind":"EXECUTOR_KIND_MCP","description":"e"}}}`)
	offerTool(t, groups, "test-group", "test-action", "d", `{"type":"object"}`)
	s := serveWith(t, groups)
	s.bind(t, actionPolicy(&resourcepb.ActionPolicy{
		Actions:   policyspec.Actions("test-group", "test-action"),
		Evaluator: &resourcepb.ActionPolicy_ArgumentSchema{ArgumentSchema: policyspec.Object(`{"properties":{"value":{"not":{"pattern":"^(?=a)(a+)+$"}}}}`)},
	}), exactActions("test-group", "test-action"))
	args := map[string]any{"value": strings.Repeat("a", 96) + "!"}
	request := envelope(t, "test-policy-pattern-timeout", "test-group", "test-action", args)
	got, err := s.submitAs(t, callerCertificate, request)
	if err != nil || got.GetState() != pending || got.GetDecision() != nil {
		t.Fatalf("evaluation failure did not leave request pending: %v, %v", got, err)
	}
	request = envelope(t, "test-policy-pattern-timeout-decided", "test-group", "test-action", args)
	request.DecidedOnly = true
	_, err = s.submitAs(t, callerCertificate, request)
	wantCode(t, "a decided-only request with indeterminate policy", err, codes.PermissionDenied)
	if got := s.listByKey(t, callerCertificate, request.GetIdempotencyKey()); len(got) != 0 {
		t.Errorf("stored decided-only request after policy failure: %v", got)
	}
}
