package orchestrationv1

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/testing/executortest"
	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	"github.com/agentydragon/ducktape/agentplane/environments/testing/servicetest"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestALaunchCreatesItsSandboxAndGrantsTheCallerWhatItNames(t *testing.T) {
	f := newFixture(t)
	launched := executortest.Result[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, `{
		"name": "test-worker", "template": "test-template", "policy_sets": ["test-extra-policy"],
		"inbox_tags": ["test-tag"], "bootstrap": "true", "wake_on_send": true, "idle_suspend_after_seconds": 600,
		"launcher_grants": ["submit_input", "send_message", "create_session", "read_turns", "wait_for_turn"]
	}`))
	sandbox := f.sandbox(t, "test-worker")
	uid := types.UID(sandbox.GetTarget().GetUid())
	if launched.Sandbox != (contract.SandboxRef{Name: "test-worker", UID: uid}) {
		t.Errorf("launch answered %v, want the Sandbox %s", launched.Sandbox, uid)
	}
	var intent struct {
		Actor struct {
			Kind            string `json:"kind"`
			ServiceSPIFFEID string `json:"service_spiffe_id"`
		} `json:"actor"`
		Request struct {
			LaunchOrigin struct {
				Caller struct {
					Namespace string `json:"namespace"`
					Name      string `json:"name"`
				} `json:"caller"`
				ActionGroup string `json:"action_group"`
			} `json:"launch_origin"`
		} `json:"request"`
	}
	if err := json.Unmarshal([]byte(f.records.CreateIntent(t, types.NamespacedName{Namespace: f.namespace, Name: "test-worker"})), &intent); err != nil {
		t.Fatal(err)
	}
	if intent.Actor.Kind != "service" || intent.Actor.ServiceSPIFFEID != peertls.ActionsURI ||
		intent.Request.LaunchOrigin.Caller.Namespace != f.caller.Namespace ||
		intent.Request.LaunchOrigin.Caller.Name != f.caller.Name || intent.Request.LaunchOrigin.ActionGroup != testGroup {
		t.Errorf("launch attribution = %+v", intent)
	}
	if want := []string{"create_session", "read_turns", "send_message", "submit_input", "wait_for_turn"}; !slices.Equal(launched.LauncherGrants, want) {
		t.Errorf("launch granted %q, want %q", launched.LauncherGrants, want)
	}
	spec := sandbox.GetConfiguration()
	if spec.GetTemplate() != "test-template" || !spec.GetRunning() || !spec.GetWakeOnSend() || spec.GetBinding().GetBootstrap() != "true" ||
		spec.GetIdleSuspendAfter().AsDuration() != 10*time.Minute ||
		sandbox.GetIdentityName() != "test-worker" || !slices.Equal(spec.GetInboxTags(), []string{"test-tag"}) {
		t.Errorf("the Sandbox's spec is %+v", spec)
	}
	// The launch created the Identity the Sandbox acts as and granted it exactly the requested sets.
	identity := f.getIdentity(t, "test-worker")
	if sandbox.GetIdentityUid() != identity.UID {
		t.Errorf("Sandbox Identity UID = %q, want %q", sandbox.GetIdentityUid(), identity.UID)
	}
	grant := f.identityGrant(t, identity)
	if grant.Spec.Subject.Identity == nil || grant.Spec.Subject.Identity.Name != "test-worker" ||
		!slices.Equal(grant.Spec.PolicySets, []string{testExtraPolicy}) ||
		len(grant.OwnerReferences) != 0 || grant.Labels[policyapi.IdentityUIDLabel] != string(identity.UID) {
		t.Errorf("the Identity grant is %+v owned by %v, labels %v", grant.Spec, grant.OwnerReferences, grant.Labels)
	}

	binding := f.policyBinding(t, "test-worker.launcher")
	if binding.Spec.Subject != (policyapi.Subject{Namespace: f.caller.Namespace, Name: f.caller.Name}) ||
		!slices.Equal(binding.Spec.PolicySets, []string{"test-worker.launcher"}) {
		t.Errorf("the launcher grant binds %+v", binding.Spec)
	}
	set := f.policySet(t, "test-worker.launcher")
	for _, owned := range []client.Object{&binding, &set} {
		if owners := owned.GetOwnerReferences(); len(owners) != 1 || owners[0].UID != uid {
			t.Errorf("%s is owned by %v, want the Sandbox alone", owned.GetName(), owners)
		}
	}

	var inbox, actions *policyapi.Rule
	for i, rule := range set.Spec.Rules {
		switch rule.Type {
		case "session_inbox_access":
			inbox = &set.Spec.Rules[i]
		case "action_auto_approve":
			actions = &set.Spec.Rules[i]
		}
	}
	if inbox == nil || !reflect.DeepEqual(inbox.Targets.Sandboxes, []policyapi.SandboxTarget{{Name: "test-worker", UID: uid}}) {
		t.Errorf("the inbox rule is %+v, want send_message to this Sandbox alone", inbox)
	}
	if actions == nil || !reflect.DeepEqual(actions.Policy.Actions, map[string]policyapi.ActionNames{testGroup: {"create_session", "read_turns", "submit_input", "wait_for_turn"}}) {
		t.Fatalf("the Action rule is %+v, want the granted Actions of this group", actions)
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(actions.Policy.Schema.Raw))
	if err != nil {
		t.Fatal(err)
	}
	rule, err := catalog.CompileSchema(document, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []struct {
		sandbox contract.SandboxRef
		matches bool
	}{
		{contract.SandboxRef{Name: "test-worker", UID: uid}, true},
		{contract.SandboxRef{Name: "test-worker", UID: "00000000-0000-0000-0000-000000000000"}, false},
		{contract.SandboxRef{Name: "test-other", UID: uid}, false},
	} {
		arguments := map[string]any{"sandbox": map[string]any{"name": request.sandbox.Name, "uid": string(request.sandbox.UID)}, "text": "hi"}
		if matched := rule.Validate(t.Context(), arguments) == nil; matched != request.matches {
			t.Errorf("the rule matches %v: %t, want %t", request.sandbox, matched, request.matches)
		}
	}
}

func TestLauncherGrantsFollowTheSandboxThroughDatabasePolicies(t *testing.T) {
	f := newFixture(t)
	first := f.launch(t, "test-worker", contract.GrantSendMessage, contract.ActionSubmitInput)
	if again := f.launch(t, "test-worker", contract.GrantSendMessage, contract.ActionSubmitInput); first != again {
		t.Fatalf("retry launched %+v, want %+v", again, first)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := f.policy.WatchPolicySets(ctx, &policypb.WatchPolicySetsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var launcher *policypb.PolicySet
	for {
		frame, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		for _, set := range frame.GetSnapshot().GetPolicySets() {
			if set.GetIdentity().GetName() == "test-worker.launcher" {
				launcher = set
			}
		}
		if frame.GetSnapshotComplete() != nil {
			break
		}
	}
	rules := launcher.GetSpec().GetRules()
	if len(rules) != 2 || rules[0].GetType() != "session_inbox_access" || rules[1].GetType() != "action_auto_approve" {
		t.Fatalf("launcher PolicySet rules = %v, want inbox and Action rules", rules)
	}
	targets := rules[0].GetTargets().GetSandboxes()
	if len(targets) != 1 || targets[0].GetName() != first.Name || targets[0].GetUid() != string(first.UID) {
		t.Fatalf("launcher grant targets = %v, want only %+v", targets, first)
	}
	actionPolicy := rules[1].GetPolicy()
	actions := actionPolicy.GetActions()[testGroup].GetValues()
	constant := actionPolicy.GetSchema().GetFields()["properties"].GetStructValue().
		GetFields()["sandbox"].GetStructValue().GetFields()["const"].GetStructValue().GetFields()
	if len(actionPolicy.GetActions()) != 1 || len(actions) != 1 || actions[0].GetStringValue() != contract.ActionSubmitInput ||
		constant["name"].GetStringValue() != first.Name || constant["uid"].GetStringValue() != string(first.UID) {
		t.Fatalf("Action grant = %v, want %s/%s only for %+v", actionPolicy, testGroup, contract.ActionSubmitInput, first)
	}

	bindings, err := f.policy.WatchPolicyBindings(ctx, &policypb.WatchPolicyBindingsRequest{
		Selector: &policypb.WatchPolicyBindingsRequest_Subject{
			Subject: &identitypb.ServiceAccount{Namespace: f.caller.Namespace, Name: f.caller.Name},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := bindings.Recv()
	if err != nil {
		t.Fatal(err)
	}
	grants := frame.GetSnapshot().GetBindings()
	if len(grants) != 1 || !slices.Equal(grants[0].GetSpec().GetPolicySets(), []string{"test-worker.launcher"}) {
		t.Fatalf("launcher's bindings = %v, want one binding of test-worker.launcher", grants)
	}
	owners := grants[0].GetOwnerReferences()
	if len(owners) != 1 || owners[0].GetKind() != reference.SandboxKind || owners[0].GetUid() != string(first.UID) {
		t.Fatalf("launcher binding owners = %v, want the Sandbox %s", owners, first.UID)
	}
}

func TestIdentityLauncherRetriesAndGrantsRemainBoundToItsIncarnation(t *testing.T) {
	f := newFixture(t)
	launcher := f.createIdentity(t, "test-launcher")
	caller := store.IdentityCaller{Identity: store.Identity{Name: launcher.Name, UID: string(launcher.UID)}}
	launch := func(caller store.Caller) executortest.Attempt {
		outcome, err := f.executor.attempt(t.Context(), store.ExecutionRequest{
			RequestID: uuid.New(), Action: store.ActionIdentity{Group: testGroup, Name: contract.ActionLaunchSandbox},
			Arguments: json.RawMessage(`{"name":"test-worker","template":"test-template","launcher_grants":["submit_input"]}`), Caller: caller,
		})
		return executortest.Attempt{T: t, Outcome: outcome, Err: err}
	}
	first := executortest.Result[Launched](launch(caller))
	if again := executortest.Result[Launched](launch(caller)); again.Sandbox != first.Sandbox {
		t.Fatalf("retry launched %+v, want %+v", again.Sandbox, first.Sandbox)
	}
	binding := f.policyBinding(t, "test-worker.launcher")
	if binding.Spec.Subject.Identity == nil || binding.Spec.Subject.Identity.Name != launcher.Name || binding.Spec.Subject.Namespace != "" || binding.Spec.Subject.Name != "" {
		t.Fatalf("launcher grant subject = %+v", binding.Spec.Subject)
	}
	if len(binding.OwnerReferences) != 1 || binding.OwnerReferences[0].Kind != reference.SandboxKind || binding.OwnerReferences[0].UID != first.Sandbox.UID ||
		binding.Labels[policyapi.IdentityUIDLabel] != string(launcher.UID) {
		t.Fatalf("launcher grant owners = %+v, labels %v", binding.OwnerReferences, binding.Labels)
	}
	var intent struct {
		Actor struct {
			Kind            string `json:"kind"`
			ServiceSPIFFEID string `json:"service_spiffe_id"`
		} `json:"actor"`
		Request struct {
			LaunchOrigin struct {
				CallerIdentity store.Identity `json:"caller_identity"`
			} `json:"launch_origin"`
		} `json:"request"`
	}
	if err := json.Unmarshal([]byte(f.records.CreateIntent(t, types.NamespacedName{Namespace: f.namespace, Name: "test-worker"})), &intent); err != nil {
		t.Fatal(err)
	}
	if intent.Actor.Kind != "service" || intent.Actor.ServiceSPIFFEID != peertls.ActionsURI || intent.Request.LaunchOrigin.CallerIdentity != caller.Identity {
		t.Fatalf("actor and effective launcher attribution = %+v", intent)
	}
	f.identities.DeleteIdentityAndWait(t, auth.Identity{Name: launcher.Name, UID: string(launcher.UID)})
	replacement := f.createIdentity(t, launcher.Name)
	if kind := launch(caller).Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ENVIRONMENT_REFUSED {
		t.Fatalf("stale Identity caller failure = %v", kind)
	}
	successor := store.IdentityCaller{Identity: store.Identity{Name: replacement.Name, UID: string(replacement.UID)}}
	if kind := launch(successor).Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_EXISTS {
		t.Fatalf("replacement Identity adopted old launch: %v", kind)
	}
	// Deleting the original Identity also removes its owned binding before the replacement exists.
	for _, retained := range f.identities.DatabasePolicyBindings(t) {
		if retained.Name == binding.Name {
			t.Fatalf("the original caller's grant survived: %+v", retained)
		}
	}
}

func TestALaunchWithoutGrantsWritesNone(t *testing.T) {
	f := newFixture(t)
	if launched := f.launch(t, "test-worker"); launched.UID == "" {
		t.Fatal("launch answered no UID")
	}
	sets := f.identities.DatabasePolicySets(t)
	bindings := f.identities.DatabasePolicyBindings(t)
	if len(sets) != 2 || len(bindings) != 0 {
		t.Errorf("after a launch without grants there are %d PolicySets and %d PolicyBindings, want the fixture's 2 sets and no bindings",
			len(sets), len(bindings))
	}
}

func TestRefusedChangedLaunchPreservesItsAdoptedIdentity(t *testing.T) {
	f := newFixture(t)
	launch := `{"name":"test-worker","template":"test-template","policy_sets":["test-extra-policy"]%s}`
	first := executortest.Result[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, fmt.Sprintf(launch, "")))
	identity := f.getIdentity(t, first.Sandbox.Name)
	uid := identity.UID
	changed := fmt.Sprintf(launch, `,"bootstrap":"different launch"`)
	if kind := f.attempt(t, f.caller, contract.ActionLaunchSandbox, changed).Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_EXISTS {
		t.Fatalf("changed launch failed %v, want sandbox_exists", kind)
	}
	if current, found := f.lookupIdentity(t, first.Sandbox.Name); !found || current.UID != uid {
		t.Fatalf("refused changed launch removed or replaced the adopted Identity: %v, %v", current, found)
	}
	if binding := f.identityGrant(t, identity); binding.Labels[policyapi.IdentityUIDLabel] != string(uid) {
		t.Fatalf("Identity binding labels = %v, want the original Identity", binding.Labels)
	}
	if sandbox := f.sandbox(t, first.Sandbox.Name); sandbox.GetTarget().GetUid() != string(first.Sandbox.UID) || sandbox.GetIdentityName() != identity.Name || sandbox.GetIdentityUid() != identity.UID {
		t.Fatalf("refused changed launch altered the original Sandbox: %v", sandbox)
	}
}

func TestRefusedNewLaunchRollsBackItsNewIdentity(t *testing.T) {
	f := newFixture(t)
	previous := f.createIdentity(t, "another-identity")
	sandbox := f.records.Seed(t, types.NamespacedName{Namespace: f.namespace, Name: "test-worker"},
		servicetest.SeedSpec{Template: "test-template", Identity: &identitypb.Identity{Name: previous.Name, Uid: previous.UID}})
	if kind := f.attempt(t, f.caller, contract.ActionLaunchSandbox, `{"name":"test-worker","template":"test-template"}`).Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_EXISTS {
		t.Fatalf("new launch failed %v, want sandbox_exists", kind)
	}
	if identity, found := f.lookupIdentity(t, sandbox.Name); found {
		t.Fatalf("new Identity after refused launch: %v, want none", identity)
	}
	if preserved := f.sandbox(t, sandbox.Name); preserved.GetTarget().GetUid() != sandbox.GetUid() {
		t.Fatalf("refused new launch replaced the existing Sandbox with %s", preserved.GetTarget().GetUid())
	}
}

type competingLaunchEnvironment struct {
	environmentpb.EnvironmentServiceClient
}

func (e competingLaunchEnvironment) CreateEnvironment(ctx context.Context, request *environmentpb.CreateEnvironmentRequest, options ...grpc.CallOption) (*identitypb.EnvironmentTarget, error) {
	if request.GetIdentityUid() == "" {
		return nil, status.Error(codes.FailedPrecondition, "launch omitted its Identity UID")
	}
	competing := proto.CloneOf(request)
	competing.Bootstrap = "competing launch"
	if _, err := e.EnvironmentServiceClient.CreateEnvironment(ctx, competing, options...); err != nil {
		return nil, err
	}
	return e.EnvironmentServiceClient.CreateEnvironment(ctx, request, options...)
}

func TestRefusedLaunchPreservesItsIdentityAdoptedByACompetingLaunch(t *testing.T) {
	f := newFixture(t)
	f.executor.environment = competingLaunchEnvironment{f.executor.environment}
	if kind := f.attempt(t, f.caller, contract.ActionLaunchSandbox, `{"name":"test-worker","template":"test-template"}`).Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_EXISTS {
		t.Fatalf("losing launch failed %v, want sandbox_exists", kind)
	}
	identity, found := f.lookupIdentity(t, "test-worker")
	if !found {
		t.Fatal("losing launch deleted the winning launch's Identity")
	}
	if sandbox := f.sandbox(t, "test-worker"); sandbox.GetIdentityName() != identity.Name || sandbox.GetIdentityUid() != identity.UID || sandbox.GetConfiguration().GetBinding().GetBootstrap() != "competing launch" {
		t.Fatalf("winning launch = %v", sandbox)
	}
}

// An attempt can end without its outcome, as when its lease is lost, and the caller then launches again: the same
// launch adopts the Sandbox and completes its grants, where no other caller or other launch can take it over.
func TestTheSameLaunchAdoptsItsSandboxAndAnotherIsRefused(t *testing.T) {
	f := newFixture(t)
	launch := `{"name": "test-worker", "template": "test-template", "policy_sets": [%s], "launcher_grants": ["send_message"]}`
	first := executortest.Result[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, fmt.Sprintf(launch, `"test-extra-policy", "test-default-policy"`)))
	f.identities.DeleteDatabasePolicyBinding(t, "test-worker.launcher")
	again := executortest.Result[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, fmt.Sprintf(launch, `"test-default-policy", "test-extra-policy"`)))
	if again.Sandbox != first.Sandbox {
		t.Errorf("the same launch answered %v, then %v", first.Sandbox, again.Sandbox)
	}
	f.policyBinding(t, "test-worker.launcher")
	other := store.ServiceAccount{Namespace: f.namespace, Name: "test-other-caller"}
	if kind := f.attempt(t, other, contract.ActionLaunchSandbox, fmt.Sprintf(launch, `"test-extra-policy"`)).Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_EXISTS {
		t.Errorf("another caller's launch of the name failed %v, want sandbox_exists", kind)
	}
	if kind := f.attempt(t, f.caller, contract.ActionLaunchSandbox, fmt.Sprintf(launch, `"test-default-policy"`)).Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_EXISTS {
		t.Errorf("another launch of the name failed %v, want sandbox_exists", kind)
	}
}

func TestALaunchNamingAPolicySetItCannotBindIsRefused(t *testing.T) {
	f := newFixture(t)
	f.launch(t, "test-worker", contract.GrantSendMessage)
	for _, test := range []struct {
		policySet string
		kind      action_servicepb.ExecutionErrorKind
	}{
		{"test-absent-policy", action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_POLICY_SET},
		// Bound to the new Sandbox's account, it would give that account the first launcher's grant.
		{"test-worker.launcher", action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_LAUNCHER_POLICY_SET},
	} {
		arguments := fmt.Sprintf(`{"name": "test-second", "template": "test-template", "policy_sets": [%q]}`, test.policySet)
		if kind := f.attempt(t, f.caller, contract.ActionLaunchSandbox, arguments).Failure(); kind != test.kind {
			t.Errorf("a launch naming %s failed %v, want %v", test.policySet, kind, test.kind)
		}
	}
	if sandbox := f.findSandbox(t, "test-second"); sandbox != nil {
		t.Errorf("a refused launch recorded the Sandbox %s", sandbox.GetTarget().GetUid())
	}
}

func TestSessionCommandsReachTheDispatcherForTheLaunchedIncarnationOnly(t *testing.T) {
	f := newFixture(t)
	launched := f.launch(t, "test-worker")
	session, command := uuid.NewString(), uuid.NewString()
	sandbox := fmt.Sprintf(`{"name": %q, "uid": %q}`, launched.Name, launched.UID)
	opening := executortest.Result[map[string]any](f.attempt(t, f.caller, contract.ActionCreateSession, fmt.Sprintf(`{
		"sandbox": %s, "session_id": %q, "setup_script": "true",
		"spec": {"harness": "HARNESS_CODEX", "model": "test-model", "cwd": "/test/{session_id}", "instructions": "test"}
	}`, sandbox, session)))
	status, _ := opening["status"].(map[string]any)
	if opening["session_id"] != session || status["materialization"] != "SESSION_MATERIALIZATION_WAITING" {
		t.Errorf("create_session answered %v", opening)
	}
	dispatch := executortest.Result[map[string]any](f.attempt(t, f.caller, contract.ActionSubmitInput,
		fmt.Sprintf(`{"sandbox": %s, "session_id": %q, "command_id": %q, "text": "hello"}`, sandbox, session, command)))
	if dispatch["command_id"] != command {
		t.Errorf("submit_input answered %v", dispatch)
	}
	want := []proto.Message{
		&dispatcherpb.CreateSessionRequest{
			SessionId: session, SetupScript: new("true"), Identity: f.sandboxIdentity(t, launched),
			Spec: &sessionpb.SessionSpec{
				Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: launched.Name, Uid: string(launched.UID)}, Harness: sessionpb.Harness_HARNESS_CODEX}}}, Model: "test-model", Cwd: "/test/" + session, Instructions: "test",
			},
		},
		&dispatcherpb.SubmitInputRequest{
			CommandId: command, SessionId: session, Text: "hello",
		},
	}
	if received := f.dispatcher.received(); !slices.EqualFunc(received, want, proto.Equal) {
		t.Errorf("the Dispatcher received %v, want %v", received, want)
	}

	// Both Sandboxes are live. Approval for the other one cannot authorize
	// a command on this Session, even when the caller knows its ID.
	other := f.launch(t, "other-worker")
	mismatched := fmt.Sprintf(`{"sandbox":{"name":%q,"uid":%q},"session_id":%q,"command_id":%q,"text":"wrong placement"}`,
		other.Name, other.UID, session, uuid.NewString())
	if kind := f.attempt(t, f.caller, contract.ActionSubmitInput, mismatched).Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SESSION_NOT_FOUND {
		t.Fatalf("input with another live Sandbox: %v", kind)
	}

	replaced := fmt.Sprintf(`{"name": %q, "uid": "00000000-0000-0000-0000-000000000000"}`, launched.Name)
	absent := fmt.Sprintf(`{"name": "test-absent", "uid": %q}`, launched.UID)
	for target, kind := range map[string]action_servicepb.ExecutionErrorKind{replaced: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_REPLACED, absent: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_NOT_FOUND} {
		arguments := fmt.Sprintf(`{"sandbox": %s, "session_id": %q, "command_id": %q, "turn_id": "test-turn"}`, target, session, command)
		if failed := f.attempt(t, f.caller, contract.ActionInterruptTurn, arguments).Failure(); failed != kind {
			t.Errorf("interrupt_turn of %s failed %v, want %v", target, failed, kind)
		}
	}
	if received := f.dispatcher.received(); len(received) != len(want) {
		t.Errorf("the Dispatcher received %d requests for other incarnations", len(received)-len(want))
	}
}

func TestCentralSamplerHarnessReachesDispatcher(t *testing.T) {
	f := newFixture(t)
	launched := f.launch(t, "test-worker")
	session := uuid.NewString()
	executortest.Result[map[string]any](f.attempt(t, f.caller, contract.ActionCreateSession, fmt.Sprintf(`{
		"sandbox": {"name": %q, "uid": %q}, "session_id": %q,
		"spec": {"harness": "HARNESS_CENTRAL_SAMPLER", "model": "test-model", "cwd": "/test/{session_id}"}
	}`, launched.Name, launched.UID, session)))
	want := &dispatcherpb.CreateSessionRequest{
		SessionId: session, Identity: f.sandboxIdentity(t, launched),
		Spec: &sessionpb.SessionSpec{
			Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironment: &sessionpb.ExactEnvironment{Name: launched.Name, Uid: string(launched.UID)}}}}, Model: "test-model", Cwd: "/test/" + session,
		},
	}
	if got := f.dispatcher.received(); len(got) != 1 || !proto.Equal(got[0], want) {
		t.Fatalf("dispatcher received %v, want %v", got, want)
	}
}

func TestADispatcherRefusalFailsAndAnyOtherErrorLeavesTheOutcomeUnknown(t *testing.T) {
	f := newFixture(t)
	launched := f.launch(t, "test-worker")
	session := uuid.NewString()
	f.dispatcher.hold(&dispatcherpb.Session{SessionId: session, Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: launched.Name, Uid: string(launched.UID)}}}}})
	arguments := fmt.Sprintf(`{"sandbox": {"name": %q, "uid": %q}, "session_id": %q, "command_id": %q, "text": "hello"}`,
		launched.Name, launched.UID, session, uuid.NewString())
	f.dispatcher.refuse(status.Error(codes.AlreadyExists, "command_id was used for other work"))
	if kind := f.attempt(t, f.caller, contract.ActionSubmitInput, arguments).Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ID_REUSED {
		t.Errorf("a refused submit_input failed %q, want id_reused", kind)
	}
	f.dispatcher.refuse(status.Error(codes.Unavailable, "dispatcher storage unavailable"))
	if attempt := f.attempt(t, f.caller, contract.ActionSubmitInput, arguments); !errors.Is(attempt.Err, worker.ErrOutcomeUnknown) {
		t.Errorf("an unavailable Dispatcher ended the attempt %s, %v; want its outcome unknown", attempt.Outcome.State, attempt.Err)
	}
}

func TestEnvironmentCreateUnavailableLeavesLaunchOutcomeUnknown(t *testing.T) {
	if err := launchError(status.Error(codes.Unavailable, "connection ended after create")); !errors.Is(err, worker.ErrOutcomeUnknown) {
		t.Fatalf("uncertain create = %v, want outcome unknown", err)
	}
}

// What list_launch_presets answers copies into launch_sandbox's and create_session's arguments as it is.
func TestThePresetsFillTheirActionsArguments(t *testing.T) {
	f := newFixture(t)
	listed := executortest.Result[PresetList](f.attempt(t, f.caller, contract.ActionListLaunchPresets, `{}`))
	preset, listedPreset := listed.Presets["test-preset"]
	if !listedPreset || len(listed.Presets) != 1 {
		t.Fatalf("list_launch_presets answered %v, want the test preset", listed)
	}
	launch, err := json.Marshal(preset.Launch)
	if err != nil {
		t.Fatal(err)
	}
	var arguments map[string]any
	if err := json.Unmarshal(launch, &arguments); err != nil {
		t.Fatal(err)
	}
	arguments["name"] = "test-worker"
	launchArguments, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	launched := executortest.Result[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, string(launchArguments))).Sandbox
	session, err := json.Marshal(map[string]any{"sandbox": launched, "session_id": uuid.NewString(), "spec": preset.CreateSession.Spec})
	if err != nil {
		t.Fatal(err)
	}
	executortest.Result[map[string]any](f.attempt(t, f.caller, contract.ActionCreateSession, string(session)))
}

func TestAnExecutorRefusesAPresetThatCannotFillItsActions(t *testing.T) {
	for name, presets := range map[string]string{
		"an unknown field": `{"p": {"title": "t", "launch": {"template": "t", "image": "i"},
			"create_session": {"spec": {"harness": "HARNESS_CODEX", "model": "m", "cwd": "/"}}}}`,
		"no harness": `{"p": {"title": "t", "launch": {"template": "t"}, "create_session": {"spec": {"model": "m", "cwd": "/"}}}}`,
		"no template": `{"p": {"title": "t", "launch": {},
			"create_session": {"spec": {"harness": "HARNESS_CLAUDE", "model": "m", "cwd": "/"}}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			binding := catalog.OrchestrationBinding{Description: "d", Namespace: "test", Presets: json.RawMessage(presets)}
			if _, err := NewExecutor(testGroup, binding, nil, nil, nil, nil, 30*time.Second, time.Second); err == nil {
				t.Error("NewExecutor() accepted the presets")
			}
		})
	}
}

// A launcher grant names an Action of this group by its name, and its rule matches the Action's `sandbox` argument.
func TestEveryGrantableActionIsOfferedAndTakesItsSandbox(t *testing.T) {
	f := newFixture(t)
	var launch struct {
		Properties struct {
			LauncherGrants struct {
				Items struct {
					Enum []string `json:"enum"`
				} `json:"items"`
			} `json:"launcher_grants"`
		} `json:"properties"`
	}
	offered := f.executor.Actions()
	if err := json.Unmarshal(offered[contract.ActionLaunchSandbox].InputSchema, &launch); err != nil {
		t.Fatal(err)
	}
	capabilities := []string{contract.GrantSendMessage, "session_read", "session_control", "session_create"}
	offeredGrants := launch.Properties.LauncherGrants.Items.Enum
	for _, capability := range capabilities {
		if !slices.Contains(offeredGrants, capability) {
			t.Errorf("missing launcher capability %s", capability)
		}
	}
	grantable := slices.DeleteFunc(offeredGrants, func(grant string) bool { return slices.Contains(capabilities, grant) })
	wantActions := f.executor.inputs.SandboxActions()
	if !slices.Equal(slices.Sorted(slices.Values(grantable)), slices.Sorted(slices.Values(wantActions))) {
		t.Errorf("launcher_grants offers %q, want this group's Actions on one Sandbox, %q", grantable, wantActions)
	}
	for _, action := range wantActions {
		var schema struct {
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(offered[action].InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(schema.Required, "sandbox") {
			t.Errorf("%s does not require the sandbox a launcher grant matches", action)
		}
	}
}
