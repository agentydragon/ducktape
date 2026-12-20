package orchestrationv1

import (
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
		"launcher_grants": ["session_read", "send_message"]
	}`))
	sandbox := f.sandbox(t, "test-worker")
	uid := types.UID(sandbox.GetUid())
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
				CallerIdentity store.Identity `json:"caller_identity"`
				ActionGroup    string         `json:"action_group"`
			} `json:"launch_origin"`
		} `json:"request"`
	}
	if err := json.Unmarshal([]byte(f.records.CreateIntent(t, types.NamespacedName{Namespace: f.namespace, Name: "test-worker"})), &intent); err != nil {
		t.Fatal(err)
	}
	if intent.Actor.Kind != "service" || intent.Actor.ServiceSPIFFEID != peertls.ActionsURI ||
		intent.Request.LaunchOrigin.CallerIdentity != f.caller.Identity || intent.Request.LaunchOrigin.ActionGroup != testGroup {
		t.Errorf("launch attribution = %+v", intent)
	}
	if want := []string{"send_message", "session_read"}; !slices.Equal(launched.LauncherGrants, want) {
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
	if grant.Spec.Subject.Identity == nil || grant.Spec.Subject.Identity.Name != "" || grant.Spec.Subject.Identity.UID != identity.UID ||
		len(grant.Spec.PolicySetRefs) != 1 || grant.Spec.PolicySetRefs[0].Name != "" || grant.Spec.PolicySetRefs[0].UID != string(f.policySet(t, testExtraPolicy).UID) ||
		len(grant.OwnerReferences) != 0 || grant.Labels[policyapi.IdentityUIDLabel] != string(identity.UID) {
		t.Errorf("the Identity grant is %+v owned by %v, labels %v", grant.Spec, grant.OwnerReferences, grant.Labels)
	}

	binding := f.policyBinding(t, "test-worker.launcher")
	if binding.Spec.Subject.Identity == nil || binding.Spec.Subject.Identity.Name != "" || binding.Spec.Subject.Identity.UID != f.caller.Identity.UID ||
		len(binding.Spec.PolicySetRefs) != 1 || binding.Spec.PolicySetRefs[0].Name != "" || binding.Spec.PolicySetRefs[0].UID == "" {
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
		case "session_access":
			actions = &set.Spec.Rules[i]
		}
	}
	if inbox == nil || !reflect.DeepEqual(inbox.Targets.Sandboxes, []policyapi.SandboxTarget{{UID: uid}}) {
		t.Errorf("the inbox rule is %+v, want send_message to this Sandbox alone", inbox)
	}
	if actions == nil || actions.TargetIdentity == nil || string(actions.TargetIdentity.UID) != identity.UID || !slices.Equal(actions.Operations, []string{"read"}) {
		t.Fatalf("expected read access to the launched Identity, got %+v", actions)
	}
}

func TestLauncherGrantsFollowTheSandboxThroughDatabasePolicies(t *testing.T) {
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
	if len(rules) != 2 || rules[0].GetType() != "session_inbox_access" || rules[1].GetType() != "session_access" {
		t.Fatalf("launcher PolicySet rules = %v, want inbox and Session rules", rules)
	}
	targets := rules[0].GetTargets().GetSandboxes()
	if len(targets) != 1 || targets[0].GetName() != "" || targets[0].GetUid() != string(first.UID) {
		t.Fatalf("launcher grant targets = %v, want only %+v", targets, first)
	}
	if rules[1].GetTargetIdentity().GetName() != "" || rules[1].GetTargetIdentity().GetUid() != f.sandboxIdentity(t, first).GetUid() {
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
	frame, err := bindings.Recv()
	if err != nil {
		t.Fatal(err)
	}
	grants := frame.GetSnapshot().GetBindings()
	if len(grants) != 1 || len(grants[0].GetSpec().GetPolicySetRefs()) != 1 || grants[0].GetSpec().GetPolicySetRefs()[0].GetUid() != launcher.GetIdentity().GetUid() {
		t.Fatalf("launcher's bindings = %v, want one binding of test-worker.launcher", grants)
	}
	owners := grants[0].GetOwnerReferences()
	if len(owners) != 1 || owners[0].GetKind() != reference.SandboxKind || owners[0].GetUid() != string(first.UID) {
		t.Fatalf("launcher binding owners = %v, want the Sandbox %s", owners, first.UID)
	}
}

func TestServiceAccountLauncherGrantRefusedBeforeLaunch(t *testing.T) {
	f := newFixture(t)
	caller := store.ServiceAccountCaller{Account: store.ServiceAccount{Namespace: f.namespace, Name: "legacy"}}
	attempt := f.attempt(t, caller, contract.ActionLaunchSandbox, `{"name":"test-worker","template":"test-template","launcher_grants":["session_read"]}`)
	if kind := attempt.Failure(); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ENVIRONMENT_REFUSED {
		t.Fatalf("legacy launcher failure = %v", kind)
	}
	if _, found := f.lookupIdentity(t, "test-worker"); found || f.findSandbox(t, "test-worker") != nil {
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
	if again := executortest.Result[Launched](launch(caller)); again.Sandbox != first.Sandbox {
		t.Fatalf("retry launched %+v, want %+v", again.Sandbox, first.Sandbox)
	}
	binding := f.policyBinding(t, "test-worker.launcher")
	if binding.Spec.Subject.Identity == nil || binding.Spec.Subject.Identity.Name != "" || binding.Spec.Subject.Identity.UID != string(launcher.UID) || binding.Spec.Subject.Namespace != "" || binding.Spec.Subject.Name != "" {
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
	if sandbox := f.sandbox(t, first.Sandbox.Name); sandbox.GetUid() != string(first.Sandbox.UID) || sandbox.GetIdentityName() != identity.Name || sandbox.GetIdentityUid() != identity.UID {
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
	if preserved := f.sandbox(t, sandbox.Name); preserved.GetUid() != sandbox.GetUid() {
		t.Fatalf("refused new launch replaced the existing Sandbox with %s", preserved.GetUid())
	}
}

type competingLaunchEnvironment struct {
	environmentpb.EnvironmentServiceClient
}

func (e competingLaunchEnvironment) CreateEnvironment(ctx context.Context, request *environmentpb.CreateEnvironmentRequest, options ...grpc.CallOption) (*environmentpb.CreateEnvironmentResponse, error) {
	if request.GetActingIdentityUid() == "" {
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
	if sandbox := f.findSandbox(t, "test-second"); sandbox != nil {
		t.Errorf("a refused launch recorded the Sandbox %s", sandbox.GetUid())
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
	if launched.Name != "test-worker" || preset.CreateSession.Spec.Model == "" {
		t.Fatal("missing launch or session defaults")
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
