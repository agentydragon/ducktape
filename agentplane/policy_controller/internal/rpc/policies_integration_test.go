package rpc

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type policyFixture struct {
	operator, provider, actions, egress policypb.PolicyServiceClient
	store                               *identitystore.Store
}

func openPolicyFixture(t *testing.T, kube client.WithWatch) policyFixture {
	t.Helper()
	store, err := identitystore.Open(t.Context(), integrationDatabase.Clone(t), 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Listen(t.Context()); err != nil {
		t.Fatal(err)
	}
	services := []string{peertls.AppURI, peertls.CrossplaneProviderAgentplaneURI, peertls.ActionsURI, peertls.EgressProxyURI}
	service, err := New(policyNS, nil, kube, services, services, []string{peertls.CrossplaneProviderAgentplaneURI}, nil, store)
	if err != nil {
		t.Fatal(err)
	}
	startInformers(t, service)
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, 5*time.Second, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, services...)
	newClient := func(id string) policypb.PolicyServiceClient {
		return policypb.NewPolicyServiceClient(grpcmethods.AsCaller(connection, id))
	}
	return policyFixture{
		operator: newClient(peertls.AppURI), provider: newClient(peertls.CrossplaneProviderAgentplaneURI),
		actions: newClient(peertls.ActionsURI), egress: newClient(peertls.EgressProxyURI), store: store,
	}
}

func TestPolicyCatalogUsesFencedCRUDAndWatches(t *testing.T) {
	f := openPolicyFixture(t, newKubeClient(t))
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

func TestPolicyBindingWatchesAndIdentityReference(t *testing.T) {
	f := openPolicyFixture(t, newKubeClient(t))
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
	request := &policypb.CreatePolicyBindingRequest{
		Name: "standing", IdempotencyKey: "standing",
		Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "agent"}}, PolicySets: []string{"base"},
		},
	}
	first, err := f.provider.CreatePolicyBinding(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	uid := first.GetBinding().GetIdentity().GetUid()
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
	report.Condition.Type = "ActionsReady"
	if _, err = f.actions.ReportPolicyBindingCondition(ctx, report); err != nil {
		t.Fatal(err)
	}
	if frame, err := stream.Recv(); err != nil || len(frame.GetUpsert().GetStatus().GetConditions()) != 1 {
		t.Fatalf("reader status event = %v, %v", frame, err)
	}
	request.Spec.PolicySets = []string{"other"}
	changed, err := f.provider.UpdatePolicyBinding(ctx, &policypb.UpdatePolicyBindingRequest{
		Name: request.Name, RecordUid: uid, Spec: request.Spec,
	})
	if err != nil || changed.GetBinding().GetIdentity().GetUid() != uid || changed.GetBinding().GetGeneration() != 2 {
		t.Fatalf("binding update = %v, %v", changed, err)
	}
	_, err = f.actions.ReportPolicyBindingCondition(ctx, report)
	wantCode(t, "stale reader generation", err, codes.Aborted)
	if _, err := f.provider.DeletePolicyBinding(ctx, &policypb.DeletePolicyBindingRequest{Name: request.Name, RecordUid: uid}); err != nil {
		t.Fatal(err)
	}
}

func egressPolicySpec(host string) *resourcepb.PolicySetSpec {
	return &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{{Type: "egress", Hosts: []string{host}}}}
}

func TestGrantAndIdentityDeletionFenceAcrossReplicas(t *testing.T) {
	f := openPolicyFixture(t, newKubeClient(t))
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

func TestLauncherGrantPinsTargetAndSubject(t *testing.T) {
	sandbox := &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Name: "target", Namespace: policyNS, UID: types.UID(uuid.NewString())}}
	f := openPolicyFixture(t, newKubeClient(t, sandbox))
	ctx := testContext(t)
	request := &policypb.PutSandboxLauncherGrantRequest{
		SandboxName: sandbox.Name, SandboxUid: string(sandbox.UID),
		Subject: &resourcepb.Subject{Namespace: "agents", Name: "launcher"}, Grants: []string{"run_arbitrary_action"},
	}
	_, err := f.actions.PutSandboxLauncherGrant(ctx, request)
	wantCode(t, "unsupported launcher grant", err, codes.InvalidArgument)
	request.Grants = []string{"send_message", "create_session"}
	if _, err := f.actions.PutSandboxLauncherGrant(ctx, request); err != nil {
		t.Fatal(err)
	}
	current, err := f.provider.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: "target.launcher"})
	if err != nil || len(current.GetPolicySet().GetSpec().GetRules()) != 2 ||
		current.GetPolicySet().GetSpec().GetRules()[0].GetTargets().GetSandboxes()[0].GetUid() != string(sandbox.UID) {
		t.Fatalf("launcher rules = %v, %v", current, err)
	}
	retry, err := f.provider.GetPolicyBinding(ctx, &policypb.GetPolicyBindingRequest{Name: "target.launcher"})
	if err != nil || retry.GetBinding().GetSpec().GetSubject().GetName() != "launcher" {
		t.Fatalf("launcher binding = %v, %v", retry, err)
	}
	if _, err := f.actions.PutSandboxLauncherGrant(ctx, request); err != nil {
		t.Fatal(err)
	}
	request.SandboxUid = uuid.NewString()
	_, err = f.actions.PutSandboxLauncherGrant(ctx, request)
	wantCode(t, "replacement Sandbox cannot reuse launcher grant", err, codes.NotFound)
}

func TestKubernetesIntentAPIUsesUIDsAndLeavesPendingRemovalVisible(t *testing.T) {
	f := openPolicyFixture(t, newKubeClient(t))
	ctx := testContext(t)
	spec := &resourcepb.ServiceAccountGrantSpec{
		ServiceAccount: &resourcepb.ServiceAccountTarget{Namespace: "test", Name: "reader"},
		RoleSets:       []string{"read"},
	}
	request := &policypb.CreateServiceAccountGrantRequest{Name: "grant", Spec: spec, IdempotencyKey: "declaration"}
	_, err := f.operator.CreateServiceAccountGrant(ctx, request)
	wantCode(t, "a regular writer cannot create native RBAC intent", err, codes.PermissionDenied)
	invalid := proto.CloneOf(request)
	invalid.Spec.RoleSets = nil
	_, err = f.provider.CreateServiceAccountGrant(ctx, invalid)
	wantCode(t, "empty role sets", err, codes.InvalidArgument)

	created, err := f.provider.CreateServiceAccountGrant(ctx, request)
	if err != nil {
		t.Fatal(err)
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
	f := openPolicyFixture(t, newKubeClient(t))
	ctx := testContext(t)
	stream, err := f.egress.WatchEgressCredentials(ctx, &policypb.WatchEgressCredentialsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := stream.Recv(); err != nil || frame.GetSnapshotComplete() == nil {
		t.Fatalf("starting snapshot: %v, %v", frame, err)
	}
	spec := &policypb.EgressCredentialSpec{
		Description: "test bearer",
		Source: &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{
			SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: "test", Key: "token"},
		}},
		Targets: []*policypb.EgressCredentialSpec_Target{{Header: "Authorization", Method: "schemeToken", Scheme: "Bearer"}},
	}
	invalid := proto.CloneOf(spec)
	invalid.Targets[0].Method = "not-a-method"
	_, err = f.provider.CreateEgressCredential(ctx, &policypb.CreateEgressCredentialRequest{Name: "example", Spec: invalid})
	wantCode(t, "invalid presentation", err, codes.InvalidArgument)
	req := &policypb.CreateEgressCredentialRequest{Name: "example", Spec: spec, IdempotencyKey: "declaration"}
	_, err = f.egress.CreateEgressCredential(ctx, req)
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
