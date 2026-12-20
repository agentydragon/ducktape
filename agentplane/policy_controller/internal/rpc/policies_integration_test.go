package rpc

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type policyFixture struct {
	operator, provider, actions, proxy, sandboxController policypb.PolicyServiceClient
	store                                                 *identitystore.Store
}

// openPolicyFixture serves PolicyService, with EnvironmentService describing sandboxes.
func openPolicyFixture(t *testing.T, sandboxes ...*sandboxRecord) policyFixture {
	t.Helper()
	store := openListeningStore(t, integrationDatabase.Clone(t))
	readers := []string{
		peertls.AppURI, peertls.CrossplaneProviderAgentplaneURI, peertls.ActionsURI, peertls.EgressProxyURI,
		peertls.SandboxControllerURI,
	}
	writers := []string{peertls.AppURI, peertls.CrossplaneProviderAgentplaneURI, peertls.ActionsURI, peertls.EgressProxyURI}
	service, err := New(policyNS, nil, newTestEnvironments(sandboxes...), readers, writers, []string{peertls.CrossplaneProviderAgentplaneURI}, nil, store)
	if err != nil {
		t.Fatal(err)
	}
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, 5*time.Second, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, readers...)
	newClient := func(id string) policypb.PolicyServiceClient {
		return policypb.NewPolicyServiceClient(grpcmethods.AsCaller(connection, id))
	}
	return policyFixture{
		operator: newClient(peertls.AppURI), provider: newClient(peertls.CrossplaneProviderAgentplaneURI),
		actions: newClient(peertls.ActionsURI), proxy: newClient(peertls.EgressProxyURI),
		sandboxController: newClient(peertls.SandboxControllerURI), store: store,
	}
}

func TestPolicyCatalogUsesFencedCRUDAndWatches(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	ss, err := f.actions.WatchPolicySets(ctx, &policypb.WatchPolicySetsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := ss.Recv(); err != nil || frame.GetSnapshotComplete() == nil {
		t.Fatalf("empty catalog snapshot = %v, %v", frame, err)
	}
	create := &policypb.CreatePolicySetRequest{Name: "base", IdempotencyKey: "original", Spec: egressPolicySpec("example.org")}
	_, err = f.operator.CreatePolicySet(ctx, create)
	wantCode(t, "generic grant writer cannot create policies", err, codes.PermissionDenied)
	set, err := f.provider.CreatePolicySet(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	uid := set.GetPolicySet().GetIdentity().GetUid()
	if retry, err := f.provider.CreatePolicySet(ctx, create); err != nil || retry.GetPolicySet().GetIdentity().GetUid() != uid {
		t.Fatalf("keyed create retry = %v, %v", retry, err)
	}
	if frame, err := ss.Recv(); err != nil || frame.GetUpsert().GetIdentity().GetUid() != uid {
		t.Fatalf("new policy event = %v, %v", frame, err)
	}
	get := &policypb.GetPolicySetRequest{Name: create.Name, CreateIdempotencyKey: create.IdempotencyKey}
	_, err = f.operator.GetPolicySet(ctx, get)
	wantCode(t, "another reader cannot find the create receipt", err, codes.NotFound)
	got, err := f.provider.GetPolicySet(ctx, get)
	if err != nil || got.GetPolicySet().GetIdentity().GetUid() != uid {
		t.Fatalf("own keyed Get = %v, %v", got, err)
	}
	changed := proto.CloneOf(create)
	changed.Spec = egressPolicySpec("changed.example.org")
	_, err = f.provider.CreatePolicySet(ctx, changed)
	wantCode(t, "another spec with the same create key", err, codes.AlreadyExists)
	update, err := f.provider.UpdatePolicySet(ctx, &policypb.UpdatePolicySetRequest{Name: create.Name, RecordUid: uid, Spec: changed.Spec})
	if err != nil || update.GetPolicySet().GetIdentity().GetUid() != uid || update.GetPolicySet().GetGeneration() != 2 {
		t.Fatalf("policy update = %v, %v", update, err)
	}
	if frame, err := ss.Recv(); err != nil || frame.GetUpsert().GetGeneration() != 2 {
		t.Fatalf("updated policy event = %v, %v", frame, err)
	}
	deleteSet := &policypb.DeletePolicySetRequest{Name: create.Name, RecordUid: uid}
	if _, err := f.provider.DeletePolicySet(ctx, deleteSet); err != nil {
		t.Fatal(err)
	}
	if frame, err := ss.Recv(); err != nil || frame.GetRemoved().GetUid() != uid {
		t.Fatalf("removed policy event = %v, %v", frame, err)
	}
	changed.IdempotencyKey = "successor"
	replacement, err := f.provider.CreatePolicySet(ctx, changed)
	if err != nil || replacement.GetPolicySet().GetIdentity().GetUid() == uid {
		t.Fatalf("replacement policy = %v, %v", replacement, err)
	}
	_, err = f.provider.GetPolicySet(ctx, get)
	wantCode(t, "keyed Get does not adopt the replacement", err, codes.NotFound)
	_, err = f.provider.CreatePolicySet(ctx, create)
	wantCode(t, "keyed Create does not adopt the replacement", err, codes.AlreadyExists)
	_, err = f.provider.DeletePolicySet(ctx, deleteSet)
	wantCode(t, "stale Delete does not delete the replacement", err, codes.Aborted)
}

func TestBoundIdentityPinsSurviveReplacement(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	create := func() string {
		t.Helper()
		created, err := f.operator.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "worker", Description: "target"})
		if err != nil {
			t.Fatal(err)
		}
		return created.GetIdentity().GetIdentity().GetUid()
	}
	uid := create()
	bound := &resourcepb.BoundIdentitySelector{Name: "worker"}
	spec := &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{{Type: "environment", Operations: []string{"read"}, Environments: []*resourcepb.EnvironmentSelector{{BoundIdentity: bound}}}}}
	request := &policypb.CreatePolicySetRequest{Name: "worker-read", Spec: spec}
	created, err := f.provider.CreatePolicySet(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	check := func(set *policypb.PolicySet, want string) {
		t.Helper()
		if got := set.GetSpec().GetRules()[0].GetEnvironments()[0].GetBoundIdentity(); got.GetUid() != want || got.GetName() != "" {
			t.Fatalf("bound Identity = %v, want only UID %q", got, want)
		}
	}
	check(created.GetPolicySet(), uid)
	if _, err := f.operator.DeleteIdentity(ctx, &policypb.DeleteIdentityRequest{Name: "worker", Namespace: policyNS, Uid: uid}); err != nil {
		t.Fatal(err)
	}
	replacement := create()
	update := &policypb.UpdatePolicySetRequest{Name: request.Name, RecordUid: created.GetPolicySet().GetIdentity().GetUid(), Spec: spec}
	spec.Rules[0].Operations = []string{"resume"}
	_, err = f.provider.UpdatePolicySet(ctx, update)
	wantCode(t, "name-only edit cannot adopt the replacement", err, codes.FailedPrecondition)
	bound.Uid = uid
	_, err = f.provider.UpdatePolicySet(ctx, update)
	wantCode(t, "stale explicit target", err, codes.NotFound)
	bound.Uid = replacement
	changed, err := f.provider.UpdatePolicySet(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	check(changed.GetPolicySet(), replacement)
	bound.Name = ""
	bound.Uid = uid
	_, err = f.provider.UpdatePolicySet(ctx, update)
	wantCode(t, "deleted UID without a name", err, codes.NotFound)
	bound.Uid = replacement
	spec.Rules[0].Environments[0].Sandbox = &resourcepb.SandboxTarget{Uid: uuid.NewString()}
	changed, err = f.provider.UpdatePolicySet(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	got := changed.GetPolicySet().GetSpec().GetRules()[0].GetEnvironments()[0]
	if !proto.Equal(got, spec.Rules[0].Environments[0]) {
		t.Fatalf("UID-only selector changed on write: %v", got)
	}
	if _, err := f.operator.DeleteIdentity(ctx, &policypb.DeleteIdentityRequest{Name: "worker", Namespace: policyNS, Uid: replacement}); err != nil {
		t.Fatal(err)
	}
	next := create()
	bound.Name, bound.Uid = "worker", ""
	_, err = f.provider.UpdatePolicySet(ctx, update)
	wantCode(t, "cannot infer a UID-only bound Identity by name", err, codes.FailedPrecondition)
	bound.Uid = next
	changed, err = f.provider.UpdatePolicySet(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	check(changed.GetPolicySet(), next)
}

func TestPolicyBindingRejectsServiceAccountWrites(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	if _, err := f.operator.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "agent", Description: "bound"}); err != nil {
		t.Fatal(err)
	}
	request := &policypb.CreatePolicyBindingRequest{Name: "standing", Spec: &resourcepb.PolicyBindingSpec{
		Subject: &resourcepb.Subject{Namespace: "agents", Name: "agent"}, PolicySetRefs: []*resourcepb.SetReference{{Name: "base"}},
	}}
	_, err := f.provider.CreatePolicyBinding(ctx, request)
	wantCode(t, "ServiceAccount subject", err, codes.InvalidArgument)
	if _, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: "base", Spec: egressPolicySpec("example.org")}); err != nil {
		t.Fatal(err)
	}
	legacy := request.Spec.Subject
	request.Spec.Subject = &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "agent"}}
	created, err := f.provider.CreatePolicyBinding(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	request.Spec.Subject = legacy
	_, err = f.provider.UpdatePolicyBinding(ctx, &policypb.UpdatePolicyBindingRequest{
		Name: request.Name, RecordUid: created.GetBinding().GetIdentity().GetUid(), Spec: request.Spec,
	})
	wantCode(t, "retarget to ServiceAccount", err, codes.InvalidArgument)
}

func TestPolicyBindingWatchesAndIdentityReference(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	subject, err := f.operator.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "agent", Description: "bound"})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := f.actions.WatchPolicyBindings(ctx, &policypb.WatchPolicyBindingsRequest{
		Selector: &policypb.WatchPolicyBindingsRequest_EveryBinding{EveryBinding: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := stream.Recv(); err != nil || frame.GetSnapshotComplete() == nil {
		t.Fatalf("empty binding catalog snapshot = %v, %v", frame, err)
	}
	for _, name := range []string{"base", "other"} {
		if _, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: name, Spec: egressPolicySpec("example.org")}); err != nil {
			t.Fatal(err)
		}
	}
	request := &policypb.CreatePolicyBindingRequest{
		Name: "standing", IdempotencyKey: "standing",
		Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "agent"}}, PolicySetRefs: []*resourcepb.SetReference{{Name: "base"}},
		},
	}
	first, err := f.provider.CreatePolicyBinding(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	uid := first.GetBinding().GetIdentity().GetUid()
	if got := first.GetBinding().GetSubjectIdentityUid(); got != subject.GetIdentity().GetIdentity().GetUid() {
		t.Fatalf("binding subject Identity UID = %q, want %q", got, subject.GetIdentity().GetIdentity().GetUid())
	}
	if frame, err := stream.Recv(); err != nil || frame.GetUpsert().GetIdentity().GetUid() != uid {
		t.Fatalf("new binding event = %v, %v", frame, err)
	}
	_, err = f.operator.DeleteIdentity(ctx, &policypb.DeleteIdentityRequest{
		Name: "agent", Namespace: policyNS, Uid: subject.GetIdentity().GetIdentity().GetUid(),
	})
	wantCode(t, "standing binding blocks Identity deletion", err, codes.FailedPrecondition)
	report := &policypb.ReportPolicyBindingConditionRequest{
		Name: request.Name, Uid: uid,
		Generation: 1, Condition: &resourcepb.Condition{Type: "EgressReady", Status: "True", Reason: "Applied"},
	}
	_, err = f.actions.ReportPolicyBindingCondition(ctx, report)
	wantCode(t, "wrong condition owner", err, codes.PermissionDenied)
	_, err = f.proxy.ReportPolicyBindingCondition(ctx, report)
	wantCode(t, "proxy can no longer report conditions", err, codes.PermissionDenied)
	report.Condition.Type = "ActionsReady"
	_, err = f.actions.ReportPolicyBindingCondition(ctx, report)
	wantCode(t, "Action Service no longer reports PolicyBinding conditions", err, codes.PermissionDenied)
	report.Condition.Type = "EnvironmentReady"
	report.Condition.Message = "controller\x00message"
	if _, err = f.sandboxController.ReportPolicyBindingCondition(ctx, report); err != nil {
		t.Fatal(err)
	}
	frame, err := stream.Recv()
	conditions := frame.GetUpsert().GetStatus().GetConditions()
	if err != nil || len(conditions) != 1 || conditions[0].GetType() != "EnvironmentReady" ||
		conditions[0].GetMessage() != report.Condition.Message {
		t.Fatalf("reader status event = %v, %v", frame, err)
	}
	other, err := f.provider.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	request.Spec = proto.CloneOf(first.GetBinding().GetSpec())
	request.Spec.PolicySetRefs = []*resourcepb.SetReference{{Uid: other.GetPolicySet().GetIdentity().GetUid()}}
	changed, err := f.provider.UpdatePolicyBinding(ctx, &policypb.UpdatePolicyBindingRequest{
		RecordUid: uid, Spec: request.Spec,
	})
	if err != nil || changed.GetBinding().GetIdentity().GetUid() != uid || changed.GetBinding().GetGeneration() != 2 {
		t.Fatalf("binding update = %v, %v", changed, err)
	}
	_, err = f.sandboxController.ReportPolicyBindingCondition(ctx, report)
	wantCode(t, "stale reader generation", err, codes.Aborted)
	if _, err := f.provider.DeletePolicyBinding(ctx, &policypb.DeletePolicyBindingRequest{RecordUid: uid}); err != nil {
		t.Fatal(err)
	}
}

func egressPolicySpec(host string) *resourcepb.PolicySetSpec {
	return &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{{Type: "egress", Hosts: []string{host}}}}
}

func TestGrantAndIdentityDeletionFenceAcrossReplicas(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	if _, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: "base", Spec: egressPolicySpec("example.org")}); err != nil {
		t.Fatal(err)
	}

	for range 8 {
		ctx := testContext(t)
		created, err := f.operator.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "same-name", Description: "one incarnation"})
		if err != nil {
			t.Fatal(err)
		}
		uid := created.GetIdentity().GetIdentity().GetUid()
		request := &policypb.GrantIdentityPolicyBindingRequest{
			IdentityName: "same-name", IdentityUid: uid,
			PolicySets: []string{"base"}, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour)), IdempotencyKey: "launch",
		}
		grant := make(chan error, 1)
		go func() {
			_, err := f.actions.GrantIdentityPolicyBinding(ctx, request)
			grant <- err
		}()
		if _, err := f.operator.DeleteIdentity(ctx, &policypb.DeleteIdentityRequest{
			Name: "same-name", Namespace: policyNS, Uid: uid,
		}); err != nil {
			t.Fatal(err)
		}
		if err := <-grant; err != nil {
			wantCode(t, "grant lost the deletion race", err, codes.NotFound)
		}
		records, err := f.store.Policies(ctx, identitystore.Binding)
		if err != nil || len(records) != 0 {
			t.Fatalf("grant survived Identity deletion: %v, %v", records, err)
		}
		_, err = f.actions.GrantIdentityPolicyBinding(ctx, request)
		wantCode(t, "old UID cannot grant", err, codes.NotFound)
	}
}

func TestLauncherBindingReplayUsesPinnedReferences(t *testing.T) {
	stored := policyapi.PolicyBindingSpec{
		Subject:       policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "launcher", UID: uuid.NewString()}},
		PolicySetRefs: []policyapi.SetReference{{Name: "target.launcher", UID: uuid.NewString()}},
	}
	previous := stored.DeepCopy()
	if sameLauncherBinding(stored, *previous) {
		t.Fatal("accepted a stored binding with names")
	}
	stored.Subject.Identity.Name = "wrong"
	if sameLauncherBinding(stored, *previous) {
		t.Fatal("conflicting legacy name was accepted")
	}
	stored.Subject.Identity.Name = ""
	stored.PolicySetRefs[0].Name = ""
	if !sameLauncherBinding(stored, *previous) {
		t.Fatal("UID-only replay failed")
	}
	stored.PolicySetRefs[0].UID = uuid.NewString()
	if sameLauncherBinding(stored, *previous) {
		t.Fatal("a same-name replacement was treated as a replay")
	}
}

func (f policyFixture) launcherIdentity(t *testing.T, name string) string {
	t.Helper()
	result, err := f.operator.CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: name, Description: "launch"})
	if err != nil {
		t.Fatal(err)
	}
	return result.GetIdentity().GetIdentity().GetUid()
}

func TestLauncherGrantPinsTargetAndSubject(t *testing.T) {
	sandbox := &sandboxRecord{namespace: policyNS, name: "target", uid: uuid.NewString(), identity: "child"}
	f := openPolicyFixture(t, sandbox)
	ctx := testContext(t)
	request := &policypb.PutSandboxLauncherGrantRequest{
		EnvironmentUid: sandbox.uid,
		Subject:        &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "launcher"}}, IdentityUid: f.launcherIdentity(t, "launcher"), Grants: []string{"run_arbitrary_action"},
	}
	_, err := f.actions.PutSandboxLauncherGrant(ctx, request)
	wantCode(t, "unsupported launcher grant", err, codes.InvalidArgument)
	request.Grants = []string{"submit_input"}
	_, err = f.actions.PutSandboxLauncherGrant(ctx, request)
	wantCode(t, "retired broker grant", err, codes.InvalidArgument)
	request.ExecutionIdentityUid = f.launcherIdentity(t, "child")
	request.Grants = []string{"session_read", "send_message"}
	legacy := proto.CloneOf(request)
	legacy.Subject = &resourcepb.Subject{Namespace: "agents", Name: "launcher"}
	legacy.IdentityUid = ""
	_, err = f.actions.PutSandboxLauncherGrant(ctx, legacy)
	wantCode(t, "ServiceAccount launcher", err, codes.InvalidArgument)
	if _, err := f.actions.PutSandboxLauncherGrant(ctx, request); err != nil {
		t.Fatal(err)
	}
	current, err := f.provider.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: "target.launcher"})
	if err != nil || len(current.GetPolicySet().GetSpec().GetRules()) != 2 ||
		current.GetPolicySet().GetSpec().GetRules()[0].GetTargets().GetSandboxes()[0].GetUid() != sandbox.uid {
		t.Fatalf("launcher rules = %v, %v", current, err)
	}
	retry, err := f.provider.GetPolicyBinding(ctx, &policypb.GetPolicyBindingRequest{Name: "target.launcher"})
	if err != nil || retry.GetBinding().GetSpec().GetSubject().GetIdentity().GetName() != "" || retry.GetBinding().GetSpec().GetSubject().GetIdentity().GetUid() != request.IdentityUid || retry.GetBinding().GetSubjectIdentityUid() != request.IdentityUid {
		t.Fatalf("launcher binding = %v, %v", retry, err)
	}
	// Neither a changed principal nor a subset of the original operations is a replay.
	changed := proto.CloneOf(request)
	changed.Subject.Identity.Name = "other"
	changed.IdentityUid = f.launcherIdentity(t, "other")
	_, err = f.actions.PutSandboxLauncherGrant(ctx, changed)
	wantCode(t, "different launcher", err, codes.AlreadyExists)
	changed = proto.CloneOf(request)
	changed.Grants = []string{"session_read"}
	_, err = f.actions.PutSandboxLauncherGrant(ctx, changed)
	wantCode(t, "different operations", err, codes.AlreadyExists)
	request.Grants = []string{"session_read", "send_message", "session_read"}
	if _, err := f.actions.PutSandboxLauncherGrant(ctx, request); err != nil {
		t.Fatal(err)
	}
	request.EnvironmentUid = uuid.NewString()
	_, err = f.actions.PutSandboxLauncherGrant(ctx, request)
	wantCode(t, "replacement Sandbox cannot reuse launcher grant", err, codes.NotFound)
}

func TestKubernetesIntentAPIUsesUIDsAndLeavesPendingRemovalVisible(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	spec := &resourcepb.ServiceAccountGrantSpec{
		ServiceAccount: &resourcepb.ServiceAccountTarget{Namespace: "test", Name: "reader"},
		RoleSetRefs:    []*resourcepb.SetReference{{Name: "read"}},
	}
	request := &policypb.CreateServiceAccountGrantRequest{Name: "grant", Spec: spec, IdempotencyKey: "declaration"}
	_, err := f.operator.CreateServiceAccountGrant(ctx, request)
	wantCode(t, "a regular writer cannot create native RBAC intent", err, codes.PermissionDenied)
	invalid := proto.CloneOf(request)
	invalid.Spec.RoleSetRefs = nil
	_, err = f.provider.CreateServiceAccountGrant(ctx, invalid)
	wantCode(t, "empty role sets", err, codes.InvalidArgument)

	_, err = f.provider.CreateServiceAccountGrant(ctx, request)
	wantCode(t, "missing role set", err, codes.NotFound)
	role, err := f.provider.CreateKubernetesRoleSet(ctx, &policypb.CreateKubernetesRoleSetRequest{
		Name: "read", IdempotencyKey: "role-set",
		Spec: &resourcepb.KubernetesRoleSetSpec{Rules: []*resourcepb.KubernetesRule{{Type: "cluster_role_binding", ClusterRole: "read"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	created, err := f.provider.CreateServiceAccountGrant(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if refs := created.GetRecord().GetSpec().GetRoleSetRefs(); len(refs) != 1 || refs[0].Name != "" || refs[0].Uid != role.GetRecord().GetIdentity().GetUid() {
		t.Fatalf("direct role refs: %v", refs)
	}
	uid := created.GetRecord().GetIdentity().GetUid()
	if _, err := uuid.Parse(uid); err != nil {
		t.Fatalf("record UID %q: %v", uid, err)
	}
	retry, err := f.provider.CreateServiceAccountGrant(ctx, request)
	if err != nil || retry.GetRecord().GetIdentity().GetUid() != uid {
		t.Fatalf("retry did not recover the existing record: %v %v", retry, err)
	}
	remove := &policypb.DeleteServiceAccountGrantRequest{Name: request.Name, RecordUid: uuid.NewString()}
	_, err = f.provider.DeleteServiceAccountGrant(ctx, remove)
	wantCode(t, "stale deletion is fenced", err, codes.Aborted)
	remove.RecordUid = uid
	_, err = f.operator.DeleteServiceAccountGrant(ctx, remove)
	wantCode(t, "a regular writer cannot revoke arbitrary grants", err, codes.PermissionDenied)
	if _, err := f.provider.DeleteServiceAccountGrant(ctx, remove); err != nil {
		t.Fatal(err)
	}
	got, err := f.provider.GetServiceAccountGrant(ctx, &policypb.GetServiceAccountGrantRequest{
		Name: request.Name, CreateIdempotencyKey: request.IdempotencyKey,
	})
	if err != nil || got.GetRecord().GetRemovalRequestedAt() == nil || got.GetRecord().GetIdentity().GetUid() != uid {
		t.Fatalf("delete did not retain a pending record: %v %v", got, err)
	}
	_, err = f.provider.UpdateServiceAccountGrant(ctx, &policypb.UpdateServiceAccountGrantRequest{
		Name: request.Name, RecordUid: uid, Spec: spec,
	})
	wantCode(t, "cannot resurrect a pending grant", err, codes.FailedPrecondition)
}

func TestCredentialCatalogPublishesDefinitionsAndFencesWrites(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	stream, err := f.proxy.WatchEgressCredentials(ctx, &policypb.WatchEgressCredentialsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := stream.Recv(); err != nil || frame.GetSnapshotComplete() == nil {
		t.Fatalf("starting snapshot: %v, %v", frame, err)
	}
	spec := testBearerCredentialSpec()
	invalid := proto.CloneOf(spec)
	invalid.Targets[0].Method = "not-a-method"
	_, err = f.provider.CreateEgressCredential(ctx, &policypb.CreateEgressCredentialRequest{Name: "example", Spec: invalid})
	wantCode(t, "invalid presentation", err, codes.InvalidArgument)
	req := &policypb.CreateEgressCredentialRequest{Name: "example", Spec: spec, IdempotencyKey: "declaration"}
	_, err = f.proxy.CreateEgressCredential(ctx, req)
	wantCode(t, "proxy cannot write definitions", err, codes.PermissionDenied)
	created, err := f.provider.CreateEgressCredential(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	uid := created.GetRecord().GetIdentity().GetUid()
	if frame, err := stream.Recv(); err != nil || !proto.Equal(frame.GetUpsert().GetSpec(), spec) {
		t.Fatalf("definition stream did not publish the exact reference and presentation: %v", err)
	}
	got, err := f.provider.GetEgressCredential(ctx, &policypb.GetEgressCredentialRequest{Name: req.Name, CreateIdempotencyKey: req.IdempotencyKey})
	if err != nil || got.GetRecord().GetIdentity().GetUid() != uid {
		t.Fatalf("keyed Get did not recover the record: %v", err)
	}
	update := &policypb.UpdateEgressCredentialRequest{Name: req.Name, RecordUid: uuid.NewString(), Spec: spec}
	_, err = f.provider.UpdateEgressCredential(ctx, update)
	wantCode(t, "foreign UID update", err, codes.Aborted)
	del := &policypb.DeleteEgressCredentialRequest{Name: req.Name, RecordUid: uid}
	if _, err := f.provider.DeleteEgressCredential(ctx, del); err != nil {
		t.Fatal(err)
	}
	if frame, err := stream.Recv(); err != nil || frame.GetRemoved().GetUid() != uid {
		t.Fatalf("removal was not published: %v", err)
	}
}

func testBearerCredentialSpec() *policypb.EgressCredentialSpec {
	return &policypb.EgressCredentialSpec{
		Description: "test bearer",
		Source: &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{
			SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: "test", Key: "token"},
		}},
		Targets: []*policypb.EgressCredentialSpec_Target{{Header: "Authorization", Method: "schemeToken", Scheme: "Bearer"}},
	}
}

func TestPolicySetCredentialPinsSurviveReplacementAndNameOnlyUpdates(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	createCredential := func(name string) string {
		t.Helper()
		created, err := f.provider.CreateEgressCredential(ctx, &policypb.CreateEgressCredentialRequest{
			Name: name, Spec: testBearerCredentialSpec(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return created.GetRecord().GetIdentity().GetUid()
	}
	original := createCredential("test-credential")
	request := &policypb.CreatePolicySetRequest{
		Name: "test-credential-policy", IdempotencyKey: "test-key",
		Spec: &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{
			{Type: "egress", Hosts: []string{"test.example"}, CredentialRef: &resourcepb.CredentialRef{Name: "test-credential"}},
			{Type: "egress", Hosts: []string{"later.example"}, CredentialRef: &resourcepb.CredentialRef{Name: "test-later"}},
		}},
	}
	checkPins := func(set *policypb.PolicySet, credential, later string) {
		t.Helper()
		rules := set.GetSpec().GetRules()
		if len(rules) != 2 || rules[0].GetCredentialRef().GetUid() != credential || rules[1].GetCredentialRef().GetUid() != later {
			t.Fatalf("stored rules = %v, want credential UIDs %s and %s", rules, credential, later)
		}
	}
	created, err := f.provider.CreatePolicySet(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	checkPins(created.GetPolicySet(), original, policyapi.UnresolvedCredentialUID)
	if _, err := f.provider.DeleteEgressCredential(ctx, &policypb.DeleteEgressCredentialRequest{Name: "test-credential", RecordUid: original}); err != nil {
		t.Fatal(err)
	}
	successor := createCredential("test-credential")
	later := createCredential("test-later")
	retried, err := f.provider.CreatePolicySet(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	policyUID := created.GetPolicySet().GetIdentity().GetUid()
	if retried.GetPolicySet().GetIdentity().GetUid() != policyUID {
		t.Fatalf("keyed retry created another PolicySet: %v", retried)
	}
	checkPins(retried.GetPolicySet(), original, policyapi.UnresolvedCredentialUID)

	update := &policypb.UpdatePolicySetRequest{Name: request.Name, RecordUid: policyUID, Spec: proto.CloneOf(request.Spec)}
	update.Spec.Rules[0].Paths = []string{"/changed"}
	changed, err := f.provider.UpdatePolicySet(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	checkPins(changed.GetPolicySet(), original, policyapi.UnresolvedCredentialUID)

	update.Spec.Rules[0].CredentialRef.Uid = successor
	update.Spec.Rules[1].CredentialRef.Uid = later
	changed, err = f.provider.UpdatePolicySet(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	checkPins(changed.GetPolicySet(), successor, later)
	update.Spec.Rules[0].CredentialRef.Uid = original
	_, err = f.provider.UpdatePolicySet(ctx, update)
	wantCode(t, "an explicit stale credential UID cannot rebind a rule", err, codes.FailedPrecondition)
}

func TestBindingEgressDiagnosticsWatchTracksSetChanges(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	subject, err := f.operator.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "agent", Description: "bound"})
	if err != nil {
		t.Fatal(err)
	}
	createSet := func(name string, spec *resourcepb.PolicySetSpec) *policypb.PolicySet {
		t.Helper()
		got, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: name, Spec: spec})
		if err != nil {
			t.Fatal(err)
		}
		return got.GetPolicySet()
	}
	good := createSet("good", &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{
		{Type: "kubernetes_cluster_role_binding", ClusterRole: "view"},
		{Type: "egress", Hosts: []string{"allowed.example.org"}},
	}})
	postgres := createSet("postgres", &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{
		{
			Type: "postgres", CredentialRef: &resourcepb.CredentialRef{Name: "db-reader"},
			Postgres: &resourcepb.PostgresRule{
				Host: "db.example.org", Port: 5432, Username: "app_reader", Databases: []string{"app"},
			},
		},
	}})
	bad := createSet("bad", &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{
		{Type: "egress", Hosts: []string{"not-allowed.example.org"}},
		{Type: "egress", Hosts: []string{strings.Repeat("x", 257)}},
	}})
	absent := createSet("absent", egressPolicySpec("original.example.org")).GetIdentity().GetUid()
	created, err := f.provider.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{
		Name: "mixed", Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "agent"}}, PolicySetRefs: []*resourcepb.SetReference{{Name: "good"}, {Name: "postgres"}, {Name: "bad"}, {Name: "absent"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.provider.DeletePolicySet(ctx, &policypb.DeletePolicySetRequest{Name: "absent", RecordUid: absent}); err != nil {
		t.Fatal(err)
	}
	proxy, err := f.proxy.WatchPolicyBindings(ctx, &policypb.WatchPolicyBindingsRequest{
		Selector: &policypb.WatchPolicyBindingsRequest_EveryBinding{EveryBinding: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := proxy.Recv(); err != nil || len(frame.GetSnapshot().GetBindings()) != 1 || !proto.Equal(frame.GetSnapshot().GetBindings()[0], created.GetBinding()) {
		t.Fatalf("proxy still receives the undecorated binding: %v, %v", frame, err)
	}
	operator, err := f.operator.WatchPolicyBindings(ctx, &policypb.WatchPolicyBindingsRequest{
		Selector:                 &policypb.WatchPolicyBindingsRequest_IdentityUid{IdentityUid: subject.GetIdentity().GetIdentity().GetUid()},
		IncludeEgressDiagnostics: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := operator.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if len(frame.GetSnapshot().GetBindings()) != 1 {
		t.Fatalf("diagnostics snapshot = %v", frame)
	}
	before := frame.GetSnapshot().GetBindings()[0]
	details := before.GetEgressDiagnostics()
	if !slices.Equal(details.GetMissingSets(), []string{absent}) ||
		len(details.GetInvalidSets()) != 1 || details.GetInvalidSets()[0].GetIdentity().GetName() != "bad" ||
		!strings.Contains(details.GetInvalidSets()[0].GetReason(), "longer than") {
		t.Fatalf("missing/invalid set diagnostics = %v", details)
	}
	resolved := details.GetResolvedSets()
	if len(resolved) != 2 || !proto.Equal(resolved[0].GetIdentity(), good.GetIdentity()) ||
		resolved[0].GetGeneration() != good.GetGeneration() || !slices.Equal(resolved[0].GetRuleIndices(), []uint32{1}) ||
		!proto.Equal(resolved[1].GetIdentity(), postgres.GetIdentity()) ||
		resolved[1].GetGeneration() != postgres.GetGeneration() || !slices.Equal(resolved[1].GetRuleIndices(), []uint32{0}) {
		t.Fatalf("exact resolved rules, including PostgreSQL = %v", resolved)
	}
	if frame, err := operator.Recv(); err != nil || frame.GetSnapshotComplete() == nil {
		t.Fatalf("diagnostics snapshot marker = %v, %v", frame, err)
	}
	// A later creation cannot satisfy the deleted pin. Fix a live set in
	// place to force diagnostics to refresh without editing the binding.
	createSet("absent", egressPolicySpec("later.example.org"))
	if _, err := f.provider.UpdatePolicySet(ctx, &policypb.UpdatePolicySetRequest{Name: "bad", RecordUid: bad.GetIdentity().GetUid(), Spec: egressPolicySpec("restored.example.org")}); err != nil {
		t.Fatal(err)
	}
	frame, err = operator.Recv()
	if err != nil {
		t.Fatal(err)
	}
	after := frame.GetUpsert()
	details = after.GetEgressDiagnostics()
	if !proto.Equal(before.GetIdentity(), after.GetIdentity()) || before.GetGeneration() != after.GetGeneration() ||
		before.GetResourceVersion() != after.GetResourceVersion() ||
		details == nil || !slices.Equal(details.GetMissingSets(), []string{absent}) || len(details.GetInvalidSets()) != 0 || len(details.GetResolvedSets()) != 3 {
		t.Fatalf("set-only update should refresh diagnostics without editing the binding: before=%v after=%v", before, after)
	}
}

func TestLauncherSessionGrantsVerifyExecutionIdentity(t *testing.T) {
	sandbox := &sandboxRecord{namespace: policyNS, name: "target", uid: uuid.NewString(), identity: "child"}
	f := openPolicyFixture(t, sandbox)
	ctx := testContext(t)
	req := &policypb.PutSandboxLauncherGrantRequest{EnvironmentUid: sandbox.uid, Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "parent"}}, IdentityUid: f.launcherIdentity(t, "parent"), ExecutionIdentityUid: uuid.NewString(), Grants: []string{"session_control", "session_create"}}
	child := f.launcherIdentity(t, "child")
	_, err := f.actions.PutSandboxLauncherGrant(ctx, req)
	wantCode(t, "wrong execution Identity", err, codes.NotFound)
	req.ExecutionIdentityUid = child
	if _, err := f.actions.PutSandboxLauncherGrant(ctx, req); err != nil {
		t.Fatal(err)
	}
	current, err := f.provider.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: "target.launcher"})
	if err != nil {
		t.Fatal(err)
	}
	rules := current.GetPolicySet().GetSpec().GetRules()
	if len(rules) != 2 || rules[0].GetTargetIdentity().GetUid() != child || rules[1].GetEnvironments()[0].GetSandbox().GetUid() != sandbox.uid {
		t.Fatalf("launcher grants: %v", rules)
	}
	env := rules[1].GetEnvironments()[0]
	if rules[0].TargetIdentity.Name != "" || env.Sandbox.Name != "" || env.GetBoundIdentity().GetUid() != child || env.BoundIdentity.Name != "" {
		t.Fatalf("expected UID-only launcher targets: %v", rules)
	}

	if _, err := f.actions.PutSandboxLauncherGrant(ctx, req); err != nil {
		t.Fatalf("retry UID-only grant: %v", err)
	}

	// Even matching names add constraints absent from the requested grant.
	rules[0].TargetIdentity.Name = sandbox.identity
	env.BoundIdentity.Name = sandbox.identity
	env.Sandbox.Name = sandbox.name
	update := &policypb.UpdatePolicySetRequest{Name: "target.launcher", RecordUid: current.PolicySet.Identity.Uid, Spec: current.PolicySet.Spec}
	if _, err := f.provider.UpdatePolicySet(ctx, update); err != nil {
		t.Fatal(err)
	}
	_, err = f.actions.PutSandboxLauncherGrant(ctx, req)
	wantCode(t, "stored named targets", err, codes.AlreadyExists)
}

func TestEditCannotRepairMissingPinsByName(t *testing.T) {
	f := openPolicyFixture(t)
	err := f.store.PolicyTransaction(t.Context(), func(tx *identitystore.PolicyTx) error {
		binding := policyapi.PolicyBindingSpec{Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "agent"}}}
		if err := pinBinding(tx, &binding, binding.DeepCopy()); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("missing subject pin: %v", err)
		}
		binding = policyapi.PolicyBindingSpec{PolicySetRefs: []policyapi.SetReference{{Name: "missing"}}}
		if err := pinBinding(tx, &binding, binding.DeepCopy()); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("missing set pin: %v", err)
		}
		desired := policyapi.PolicyBindingSpec{PolicySetRefs: []policyapi.SetReference{{Name: "missing"}}}
		if err := pinBinding(tx, &desired, &binding); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("unresolved stored reference was repaired by name: %v", err)
		}
		grant := &policyapi.ServiceAccountGrant{Spec: policyapi.ServiceAccountGrantSpec{RoleSetRefs: []policyapi.SetReference{{Name: "missing"}}}}
		desiredGrant := &policyapi.ServiceAccountGrant{Spec: policyapi.ServiceAccountGrantSpec{RoleSetRefs: []policyapi.SetReference{{Name: "missing"}}}}
		if err := pinReferences(tx, desiredGrant, grant); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("unresolved stored role reference was repaired by name: %v", err)
		}
		set := policyapi.PolicySetSpec{Rules: []policyapi.Rule{{CredentialRef: &policyapi.CredentialRef{Name: "missing"}}}}
		if err := tx.PinPolicySetCredentials(&set, set.DeepCopy()); !errors.Is(err, identitystore.ErrCredentialReference) {
			t.Fatalf("missing credential pin: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBindingPreservesPinsThroughRetryAndUpdate(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := testContext(t)
	subject, err := f.operator.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "agent", Description: "test subject"})
	if err != nil {
		t.Fatal(err)
	}
	createSet := func(name string) string {
		t.Helper()
		set, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: name, Spec: egressPolicySpec("example.org")})
		if err != nil {
			t.Fatal(err)
		}
		return set.GetPolicySet().GetIdentity().GetUid()
	}
	first := createSet("base")
	uidOnly := &policypb.CreatePolicyBindingRequest{Name: "direct", Spec: &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Uid: subject.GetIdentity().GetIdentity().GetUid()}},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: first}, {Uid: createSet("other")}},
	}}
	direct, err := f.provider.CreatePolicyBinding(ctx, uidOnly)
	if err != nil || !proto.Equal(direct.GetBinding().GetSpec(), uidOnly.Spec) {
		t.Fatalf("UID-only binding: %v, %v", direct, err)
	}
	update := &policypb.UpdatePolicyBindingRequest{Name: uidOnly.Name, RecordUid: direct.GetBinding().GetIdentity().GetUid(), Spec: proto.CloneOf(uidOnly.Spec)}
	update.Spec.Subject.Identity = &resourcepb.IdentityRef{Name: "agent"}
	_, err = f.provider.UpdatePolicyBinding(ctx, update)
	wantCode(t, "cannot infer a UID-only subject by name", err, codes.FailedPrecondition)
	update.Spec.Subject.Identity.Uid = subject.GetIdentity().GetIdentity().GetUid()
	update.Spec.PolicySetRefs[1].Name = "other"
	if _, err := f.provider.UpdatePolicyBinding(ctx, update); err != nil {
		t.Fatalf("explicit pins: %v", err)
	}
	update.Spec.PolicySetRefs[1].Uid = ""
	_, err = f.provider.UpdatePolicyBinding(ctx, update)
	wantCode(t, "cannot infer a set pin", err, codes.FailedPrecondition)
	update.Spec.PolicySetRefs[1].Uid = direct.GetBinding().GetSpec().GetPolicySetRefs()[1].Uid
	uidOnly.Name = "unknown"
	uidOnly.Spec.PolicySetRefs[0].Uid = uuid.NewString()
	_, err = f.provider.CreatePolicyBinding(ctx, uidOnly)
	wantCode(t, "unknown PolicySet UID", err, codes.NotFound)
	request := &policypb.CreatePolicyBindingRequest{Name: "binding", IdempotencyKey: "one", Spec: &resourcepb.PolicyBindingSpec{
		Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "agent"}}, PolicySetRefs: []*resourcepb.SetReference{{Name: "base"}, {Name: "missing"}},
	}}
	_, err = f.provider.CreatePolicyBinding(ctx, request)
	wantCode(t, "missing set has no UID", err, codes.NotFound)
	extra := createSet("missing")
	check := func(binding *policypb.PolicyBinding, expected string) {
		t.Helper()
		refs := binding.GetSpec().GetPolicySetRefs()
		if len(refs) != 2 || refs[0].Name != "" || refs[0].Uid != expected || refs[1].Name != "" || refs[1].Uid != extra || binding.GetSpec().GetSubject().GetIdentity().GetName() != "" {
			t.Fatalf("direct refs: %v", refs)
		}
		if binding.GetSpec().GetSubject().GetIdentity().GetUid() != subject.GetIdentity().GetIdentity().GetUid() {
			t.Fatalf("binding lost UID references: %v", binding)
		}
	}
	created, err := f.provider.CreatePolicyBinding(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	check(created.GetBinding(), first)
	record, err := f.store.Policy(ctx, identitystore.Binding, request.Name)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(record.Object)
	if strings.Contains(raw, `"policySets"`) || strings.Contains(raw, `"policySetUids"`) || !strings.Contains(raw, `"policySetRefs"`) {
		t.Fatalf("expected only direct references in storage: %s", raw)
	}
	if _, err := f.provider.DeletePolicySet(ctx, &policypb.DeletePolicySetRequest{Name: "base", RecordUid: first}); err != nil {
		t.Fatal(err)
	}
	second := createSet("base")
	update.Spec.PolicySetRefs[0] = &resourcepb.SetReference{Name: "base"}
	_, err = f.provider.UpdatePolicyBinding(ctx, update)
	wantCode(t, "cannot follow a replacement in a mixed binding", err, codes.FailedPrecondition)
	replayed, err := f.provider.CreatePolicyBinding(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	check(replayed.GetBinding(), first)
	edit := &policypb.UpdatePolicyBindingRequest{Name: request.Name, RecordUid: created.GetBinding().GetIdentity().GetUid(), Spec: proto.CloneOf(request.Spec)}
	edit.Spec.ExpiresAt = timestamppb.New(time.Now().Add(time.Hour))
	_, err = f.provider.UpdatePolicyBinding(ctx, edit)
	wantCode(t, "name-only edit after replacement", err, codes.FailedPrecondition)
	edit.Spec.Subject.Identity.Uid = subject.GetIdentity().GetIdentity().GetUid()
	edit.Spec.PolicySetRefs = []*resourcepb.SetReference{{Name: "base", Uid: second}, {Uid: extra}}
	edit.Spec.PolicySetRefs = append(edit.Spec.PolicySetRefs, &resourcepb.SetReference{Name: "base", Uid: first})
	_, err = f.provider.UpdatePolicyBinding(ctx, edit)
	wantCode(t, "conflicting pins for the same name", err, codes.InvalidArgument)
	edit.Spec.PolicySetRefs = edit.Spec.PolicySetRefs[:2]
	rebound, err := f.provider.UpdatePolicyBinding(ctx, edit)
	if err != nil {
		t.Fatal(err)
	}
	check(rebound.GetBinding(), second)
	edit.Spec.PolicySetRefs[0].Uid = first
	_, err = f.provider.UpdatePolicyBinding(ctx, edit)
	wantCode(t, "stale rebind", err, codes.Aborted)
}

func TestRetiredSetFieldsStayReserved(t *testing.T) {
	binding := (&resourcepb.PolicyBindingSpec{}).ProtoReflect().Descriptor()
	grant := (&resourcepb.ServiceAccountGrantSpec{}).ProtoReflect().Descriptor()
	for _, spec := range []proto.Message{&resourcepb.PolicyBindingSpec{}, &resourcepb.ServiceAccountGrantSpec{}} {
		desc := spec.ProtoReflect().Descriptor()
		if !desc.ReservedRanges().Has(2) || !desc.ReservedRanges().Has(4) {
			t.Errorf("%s must reserve the former set list and UID map numbers", desc.FullName())
		}
	}
	if !binding.ReservedNames().Has("policy_sets") || !binding.ReservedNames().Has("policy_set_uids") ||
		!grant.ReservedNames().Has("role_sets") || !grant.ReservedNames().Has("role_set_uids") {
		t.Error("the former set list and UID map names must remain reserved")
	}
	if refs := binding.Fields().ByName("policy_set_refs"); refs == nil || refs.Number() != 5 {
		t.Error("policy_set_refs must remain field 5")
	}
	if refs := grant.Fields().ByName("role_set_refs"); refs == nil || refs.Number() != 5 {
		t.Error("role_set_refs must remain field 5")
	}
}

func TestStoredGrantPins(t *testing.T) {
	uid := uuid.NewString()
	id := &policyapi.IdentityRef{UID: uuid.NewString()}
	binding := &policyapi.PolicyBinding{ObjectMeta: newPolicyMeta("test", "binding")}
	binding.Spec.Subject.Identity = id
	binding.Spec.ExpiresAt = &binding.CreationTimestamp
	grant := &policyapi.ServiceAccountGrant{ObjectMeta: newPolicyMeta("test", "grant")}
	grant.Spec.ServiceAccount = policyapi.ServiceAccountTarget{Namespace: "test", Name: "reader"}
	grant.Spec.ExpiresAt = &grant.CreationTimestamp
	for _, refs := range [][]policyapi.SetReference{
		nil,
		{{}},
		{{UID: uuid.Nil.String()}},
		{{UID: "malformed"}},
		{{Name: "read"}},
		{{UID: uid}, {Name: "other", UID: uuid.NewString()}},
	} {
		binding.Spec.PolicySetRefs = refs
		grant.Spec.RoleSetRefs = refs
		for _, obj := range []policyObject{binding, grant} {
			if _, err := marshalPolicy(obj); err == nil {
				t.Fatalf("%T accepted invalid references: %+v", obj, refs)
			}
		}
	}
	refs := []policyapi.SetReference{{UID: uid}, {UID: uuid.NewString()}, {UID: uid}}
	binding.Spec.PolicySetRefs = refs
	grant.Spec.RoleSetRefs = refs
	for _, invalid := range []*policyapi.IdentityRef{{}, {UID: uuid.Nil.String()}, {Name: "old", UID: id.UID}} {
		binding.Spec.Subject.Identity = invalid
		if _, err := marshalPolicy(binding); err == nil {
			t.Fatalf("accepted invalid subject: %+v", invalid)
		}
	}
	binding.Spec.Subject.Identity = id
	for _, obj := range []policyObject{binding, grant} {
		want, err := json.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		got, err := marshalPolicy(obj)
		if err != nil || string(got) != string(want) {
			t.Fatalf("%T storage format changed: got %s, %v; want %s", obj, got, err, want)
		}
	}
}
