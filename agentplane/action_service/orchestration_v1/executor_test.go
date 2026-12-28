package orchestrationv1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/testing/executortest"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/servicetest"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/types"
)

func checkLauncherOwner(t *testing.T, what string, uid types.UID, owner *policypb.PolicyEnvironmentOwner, legacy []*kubernetespb.OwnerReference) {
	t.Helper()
	if uid == "" || owner.GetUid() != string(uid) || owner.GetControllerManaged() || len(legacy) != 0 {
		t.Errorf("%s owner = %v, legacy references = %v, want only non-controller Environment %s", what, owner, legacy, uid)
	}
}

func TestALaunchCreatesItsEnvironmentAndGrantsTheCallerWhatItNames(t *testing.T) {
	f := newFixture(t)
	launched := executortest.Result[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, `{
		"name": "test-worker", "template": "test-template", "policy_sets": ["test-extra-policy"],
		"inbox_tags": ["test-tag"], "wake_on_send": true, "idle_suspend_after_seconds": 600,
		"launcher_grants": ["session_read", "send_message"]
	}`))
	environment := f.environment(t, "test-worker")
	uid := types.UID(environment.GetUid())
	if launched.Environment != (contract.EnvironmentRef{Name: "test-worker", UID: uid}) {
		t.Errorf("launch answered %v, want the Sandbox %s", launched.Environment, uid)
	}
	actor, intent := f.records.CreateIntent(t, types.NamespacedName{Namespace: f.namespace, Name: "test-worker"})
	origin := intent.GetLaunchOrigin()
	id := origin.GetCallerIdentity()
	if actor != peertls.ActionsURI || id.GetName() != f.caller.Identity.Name || id.GetUid() != f.caller.Identity.UID || origin.GetActionGroup() != testGroup {
		t.Errorf("launch actor %q, origin %v", actor, origin)
	}
	if want := []string{"send_message", "session_read"}; !slices.Equal(launched.LauncherGrants, want) {
		t.Errorf("launch granted %q, want %q", launched.LauncherGrants, want)
	}
	spec := environment.GetConfiguration()
	if spec.GetTemplate() != "test-template" || !spec.GetRunning() || !spec.GetWakeOnSend() ||
		spec.GetIdleSuspendAfter().AsDuration() != 10*time.Minute ||
		environment.GetIdentityName() != "test-worker" || !slices.Equal(spec.GetInboxTags(), []string{"test-tag"}) {
		t.Errorf("the Sandbox's spec is %+v", spec)
	}
	// The launch created the Identity the Sandbox acts as and granted it exactly the requested sets.
	identity := f.getIdentity(t, "test-worker")
	if environment.GetIdentityUid() != identity.UID {
		t.Errorf("Sandbox Identity UID = %q, want %q", environment.GetIdentityUid(), identity.UID)
	}
	grant := f.identityGrant(t, identity)
	subject, refs := grant.GetSpec().GetSubject().GetIdentity(), grant.GetSpec().GetPolicySetRefs()
	if subject == nil || subject.GetName() != "" || subject.GetUid() != identity.UID ||
		len(refs) != 1 || refs[0].GetName() != "" || refs[0].GetUid() != f.policySet(t, testExtraPolicy).UID ||
		resolution.HasOwner(grant) || grant.GetLabels()[resolution.IdentityUIDLabel] != identity.UID {
		t.Errorf("the Identity grant is %v", grant)
	}

	binding := f.policyBinding(t, "test-worker.launcher")
	set := f.policySet(t, "test-worker.launcher")
	subject, refs = binding.GetSpec().GetSubject().GetIdentity(), binding.GetSpec().GetPolicySetRefs()
	if subject == nil || subject.GetName() != "" || subject.GetUid() != f.caller.Identity.UID ||
		len(refs) != 1 || refs[0].GetName() != "" || refs[0].GetUid() != set.UID {
		t.Errorf("the launcher grant binds %v", binding.GetSpec())
	}
	checkLauncherOwner(t, "launcher binding", uid, binding.GetEnvironmentOwner(), binding.GetOwnerReferences())
	checkLauncherOwner(t, "launcher set", uid, set.EnvironmentOwner, set.OwnerReferences)

	var inbox *resourcepb.SandboxTargets
	var actions *resourcepb.SessionAccess
	for _, grant := range set.Spec.GetGrants() {
		if grant.GetSendMessage() != nil {
			inbox = grant.GetSendMessage()
		}
		if grant.GetSession() != nil {
			actions = grant.GetSession()
		}
	}
	if environments := inbox.GetSandboxes(); len(environments) != 1 || environments[0].GetName() != "" || environments[0].GetUid() != string(uid) {
		t.Errorf("the inbox rule is %v, want send_message to this Sandbox alone", inbox)
	}
	if actions.GetTargetIdentity().GetUid() != identity.UID || !slices.Equal(actions.GetOperations(), []resourcepb.SessionAccess_Operation{resourcepb.SessionAccess_OPERATION_READ}) {
		t.Fatalf("expected read access to the launched Identity, got %v", actions)
	}
}

func TestLauncherGrantsFollowTheEnvironmentThroughDatabasePolicies(t *testing.T) {
	f := newFixture(t)
	first := f.launch(t, "test-worker", contract.GrantSendMessage, "session_read")
	if again := f.launch(t, "test-worker", contract.GrantSendMessage, "session_read"); first != again {
		t.Fatalf("retry launched %+v, want %+v", again, first)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := f.policy.WatchPolicySets(ctx, &policypb.WatchPolicySetsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var launcher *policypb.PolicySet
	for _, set := range grpcstream.Opening(t, stream) {
		if set.GetIdentity().GetName() == "test-worker.launcher" {
			launcher = set
		}
	}
	rules := launcher.GetSpec().GetGrants()
	if len(rules) != 2 || rules[0].GetSendMessage() == nil || rules[1].GetSession() == nil {
		t.Fatalf("launcher PolicySet rules = %v, want inbox and Session rules", rules)
	}
	targets := rules[0].GetSendMessage().GetSandboxes()
	if len(targets) != 1 || targets[0].GetName() != "" || targets[0].GetUid() != string(first.UID) {
		t.Fatalf("launcher grant targets = %v, want only %+v", targets, first)
	}
	if rules[1].GetSession().GetTargetIdentity().GetName() != "" || rules[1].GetSession().GetTargetIdentity().GetUid() != f.environmentIdentity(t, first).GetUid() {
		t.Fatalf("Session grant targets the wrong Identity: %v", rules[1])
	}

	bindings, err := f.policy.WatchPolicyBindings(ctx, &policypb.WatchPolicyBindingsRequest{
		Selector: &policypb.WatchPolicyBindingsRequest_IdentityUid{
			IdentityUid: f.caller.Identity.UID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	grants := grpcstream.Opening(t, bindings)
	if len(grants) != 1 || len(grants[0].GetSpec().GetPolicySetRefs()) != 1 || grants[0].GetSpec().GetPolicySetRefs()[0].GetUid() != launcher.GetIdentity().GetUid() {
		t.Fatalf("launcher's bindings = %v, want one binding of test-worker.launcher", grants)
	}
	checkLauncherOwner(t, "watched launcher binding", first.UID, grants[0].GetEnvironmentOwner(), grants[0].GetOwnerReferences())
	if got := grants[0].GetLabels()[resolution.IdentityUIDLabel]; got != f.caller.Identity.UID {
		t.Errorf("watched launcher Identity UID = %q, want %q", got, f.caller.Identity.UID)
	}
}

func TestServiceAccountLauncherGrantRefusedBeforeLaunch(t *testing.T) {
	f := newFixture(t)
	caller := store.ServiceAccountCaller{Account: store.ServiceAccount{Namespace: f.namespace, Name: "legacy"}}
	attempt := f.attempt(t, caller, contract.ActionLaunchSandbox, `{"name":"test-worker","template":"test-template","launcher_grants":["session_read"]}`)
	if kind := attempt.Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ENVIRONMENT_REFUSED {
		t.Fatalf("legacy launcher failure = %v", kind)
	}
	if _, found := f.lookupIdentity(t, "test-worker"); found || f.findEnvironment(t, "test-worker") != nil {
		t.Fatal("refused grant left launch resources")
	}
}

func TestIdentityLauncherRetriesAndGrantsRemainBoundToItsIncarnation(t *testing.T) {
	f := newFixture(t)
	launcher := f.createIdentity(t, "test-launcher")
	caller := store.IdentityCaller{Identity: store.Identity{Name: launcher.Name, UID: string(launcher.UID)}}
	launch := func(caller store.Caller) executortest.Attempt {
		return f.attempt(t, caller, contract.ActionLaunchSandbox, `{"name":"test-worker","template":"test-template","launcher_grants":["session_read"]}`)
	}
	first := executortest.Result[Launched](launch(caller))
	if again := executortest.Result[Launched](launch(caller)); again.Environment != first.Environment {
		t.Fatalf("retry launched %+v, want %+v", again.Environment, first.Environment)
	}
	binding := f.policyBinding(t, "test-worker.launcher")
	subject := binding.GetSpec().GetSubject()
	if subject.GetIdentity() == nil || subject.GetIdentity().GetName() != "" || subject.GetIdentity().GetUid() != string(launcher.UID) ||
		subject.GetNamespace() != "" || subject.GetName() != "" {
		t.Fatalf("launcher grant subject = %v", subject)
	}
	checkLauncherOwner(t, "retried launcher binding", first.Environment.UID, binding.GetEnvironmentOwner(), binding.GetOwnerReferences())
	if got := binding.GetLabels()[resolution.IdentityUIDLabel]; got != string(launcher.UID) {
		t.Fatalf("launcher Identity UID = %q, want %q", got, launcher.UID)
	}
	actor, intent := f.records.CreateIntent(t, types.NamespacedName{Namespace: f.namespace, Name: "test-worker"})
	origin := intent.GetLaunchOrigin()
	id := origin.GetCallerIdentity()
	if actor != peertls.ActionsURI || id.GetName() != caller.Identity.Name || id.GetUid() != caller.Identity.UID {
		t.Errorf("launch actor %q, origin %v", actor, origin)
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
		if retained.GetIdentity().GetName() == binding.GetIdentity().GetName() {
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
	identity := f.getIdentity(t, first.Environment.Name)
	uid := identity.UID
	changed := fmt.Sprintf(launch, `,"wake_on_send":true`)
	if kind := f.attempt(t, f.caller, contract.ActionLaunchSandbox, changed).Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_EXISTS {
		t.Fatalf("changed launch failed %v, want sandbox_exists", kind)
	}
	if current, found := f.lookupIdentity(t, first.Environment.Name); !found || current.UID != uid {
		t.Fatalf("refused changed launch removed or replaced the adopted Identity: %v, %v", current, found)
	}
	if binding := f.identityGrant(t, identity); binding.GetLabels()[resolution.IdentityUIDLabel] != string(uid) {
		t.Fatalf("Identity binding labels = %v, want the original Identity", binding.GetLabels())
	}
	if environment := f.environment(t, first.Environment.Name); environment.GetUid() != string(first.Environment.UID) || environment.GetIdentityName() != identity.Name || environment.GetIdentityUid() != identity.UID {
		t.Fatalf("refused changed launch altered the original Sandbox: %v", environment)
	}
}

func TestRefusedNewLaunchRollsBackItsNewIdentity(t *testing.T) {
	f := newFixture(t)
	previous := f.createIdentity(t, "another-identity")
	environment := f.records.Seed(t, types.NamespacedName{Namespace: f.namespace, Name: "test-worker"},
		servicetest.SeedSpec{Template: "test-template", Identity: &identitypb.Identity{Name: previous.Name, Uid: previous.UID}})
	if kind := f.attempt(t, f.caller, contract.ActionLaunchSandbox, `{"name":"test-worker","template":"test-template"}`).Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_EXISTS {
		t.Fatalf("new launch failed %v, want sandbox_exists", kind)
	}
	if identity, found := f.lookupIdentity(t, environment.Name); found {
		t.Fatalf("new Identity after refused launch: %v, want none", identity)
	}
	if preserved := f.environment(t, environment.Name); preserved.GetUid() != environment.GetUid() {
		t.Fatalf("refused new launch replaced the existing Sandbox with %s", preserved.GetUid())
	}
}

type recordingLaunchEnvironment struct {
	environmentpb.EnvironmentServiceClient
	requests []*environmentpb.CreateEnvironmentRequest
}

func (e *recordingLaunchEnvironment) CreateEnvironment(_ context.Context, request *environmentpb.CreateEnvironmentRequest, _ ...grpc.CallOption) (*environmentpb.CreateEnvironmentResponse, error) {
	e.requests = append(e.requests, proto.CloneOf(request))
	return &environmentpb.CreateEnvironmentResponse{Name: request.Name, Uid: "worker-uid"}, nil
}

func (e *recordingLaunchEnvironment) GetEnvironment(_ context.Context, request *environmentpb.GetEnvironmentRequest, _ ...grpc.CallOption) (*environmentpb.GetEnvironmentResponse, error) {
	return &environmentpb.GetEnvironmentResponse{Environment: &environmentpb.EnvironmentDescriptor{Name: "test-worker", Uid: request.EnvironmentUid}}, nil
}

func TestLaunchReplaysReviewedVolumePairWithIdentityOrigin(t *testing.T) {
	f := newFixture(t)
	recorder := &recordingLaunchEnvironment{EnvironmentServiceClient: f.executor.environment}
	f.executor.environment = recorder
	const workspace = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const harness = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	args := fmt.Sprintf(`{"name":"test-worker","template":"test-template","workspace_volume_uid":%q,"harness_store_uid":%q}`, workspace, harness)
	for range 2 {
		executortest.Result[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, args))
	}
	if len(recorder.requests) != 2 || !proto.Equal(recorder.requests[0], recorder.requests[1]) {
		t.Fatalf("launch replay changed: %v", recorder.requests)
	}
	r := recorder.requests[0]
	origin := r.GetLaunchOrigin()
	if r.GetWorkspaceVolumeUid() != workspace || r.GetHarnessStoreUid() != harness || r.GetTemplate() != "test-template" ||
		r.GetActingIdentityUid() != f.getIdentity(t, "test-worker").UID || origin.GetActionGroup() != testGroup ||
		!proto.Equal(origin.GetCallerIdentity(), &identitypb.Identity{Uid: f.caller.Identity.UID}) {
		t.Fatalf("launch intent = %v", r)
	}
}

type competingLaunchEnvironment struct {
	environmentpb.EnvironmentServiceClient
}

func (e competingLaunchEnvironment) CreateEnvironment(ctx context.Context, request *environmentpb.CreateEnvironmentRequest, options ...grpc.CallOption) (*environmentpb.CreateEnvironmentResponse, error) {
	if request.GetActingIdentityUid() == "" {
		return nil, status.Error(codes.FailedPrecondition, "launch omitted its Identity UID")
	}
	if sender := request.GetLaunchOrigin().GetCallerIdentity(); sender.GetUid() == "" || sender.GetName() != "" {
		return nil, status.Error(codes.FailedPrecondition, "expected a UID-only launcher")
	}
	competing := proto.CloneOf(request)
	competing.WakeOnSend = true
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
	if environment := f.environment(t, "test-worker"); environment.GetIdentityName() != identity.Name || environment.GetIdentityUid() != identity.UID || !environment.GetConfiguration().GetWakeOnSend() {
		t.Fatalf("winning launch = %v", environment)
	}
}

// An attempt can end without its outcome, as when its lease is lost, and the caller then launches again: the same
// launch adopts the Sandbox and completes its grants, where no other caller or other launch can take it over.
func TestTheSameLaunchAdoptsItsEnvironmentAndAnotherIsRefused(t *testing.T) {
	f := newFixture(t)
	launch := `{"name": "test-worker", "template": "test-template", "policy_sets": [%s], "launcher_grants": ["send_message"]}`
	first := executortest.Result[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, fmt.Sprintf(launch, `"test-extra-policy", "test-default-policy"`)))
	f.identities.DeleteDatabasePolicyBinding(t, "test-worker.launcher")
	again := executortest.Result[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, fmt.Sprintf(launch, `"test-default-policy", "test-extra-policy"`)))
	if again.Environment != first.Environment {
		t.Errorf("the same launch answered %v, then %v", first.Environment, again.Environment)
	}
	f.policyBinding(t, "test-worker.launcher")
	otherIdentity := f.createIdentity(t, "test-other-caller")
	other := store.IdentityCaller{Identity: store.Identity{Name: otherIdentity.Name, UID: otherIdentity.UID}}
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
	if environment := f.findEnvironment(t, "test-second"); environment != nil {
		t.Errorf("a refused launch recorded the Sandbox %s", environment.GetUid())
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
	launched := executortest.Result[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, string(launchArguments))).Environment
	if launched.Name != "test-worker" || preset.CreateSession.Spec.Model == "" {
		t.Fatal("missing launch or session defaults")
	}
}

func TestLegacyPresetDropsRetiredScript(t *testing.T) {
	presets, err := parsePresets(json.RawMessage(`{"p":{"title":"t","launch":{"template":"t","bootstrap":"exit 1"},
		"create_session":{"spec":{"harness":"HARNESS_CODEX","model":"m","cwd":"/"},"setup_script":"echo setup"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	launch, err := json.Marshal(presets["p"].Launch)
	if err != nil || string(launch) != `{"template":"t"}` || presets["p"].CreateSession.SetupScript != "echo setup" {
		t.Fatalf("preset = %+v, launch = %s, err = %v", presets["p"], launch, err)
	}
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
			if _, err := NewExecutor(testGroup, binding, nil, nil, 30*time.Second, time.Second); err == nil {
				t.Error("NewExecutor() accepted the presets")
			}
		})
	}
}
