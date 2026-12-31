package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"k8s.io/apimachinery/pkg/types"
)

func TestIdentityResumeProjectionAndDelegatedAdmissionFollowCurrentGrant(t *testing.T) {
	environment := environmentObject(environmentUID)
	environment.Spec.Identity = &environmentapi.IdentityRef{}
	objects := readerWithEnvironments(t, environment)
	policy := newPolicy(t)
	identity := policy.CreateIdentityAndWait(t, "test-agent")
	environment.Spec.Identity.UID = identity.UID
	objects.record(t, environment)
	rules := access.NewIndex()
	rules.PutIdentity(identity.UID)
	var policyError error
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: policy.View(),
		EnvironmentRules: rules, PolicyReady: func() error { return policyError },
	})
	if err != nil {
		t.Fatal(err)
	}
	rpc := serveIdentityDiscoveryWithLifecycle(t, policy, objects, runtimeconfig.Catalog{}, manager)
	ctx := delegatedServiceContext(t, peertls.ActionsURI, identity)
	target := &identitypb.EnvironmentTarget{Namespace: environment.Namespace, Name: environment.Name, Uid: string(environment.UID)}
	get := &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}
	viewResponse, err := rpc.GetEnvironment(ctx, get)
	view := viewResponse.GetEnvironment()
	if err != nil || view.GetActions().GetResumeEligibility() != nil || view.GetActions().GetResumeToken() != "" {
		t.Fatalf("ungranted projection = %v, %v", view, err)
	}
	token := lifecycle.NewResumeToken(target, environment.Spec.WakeGeneration)
	request := &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: target.GetUid(), ResumeToken: token}
	if _, err := rpc.ResumeEnvironment(ctx, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted own resume = %v", err)
	}
	const policySetUID = "00000000-0000-4000-8000-00000000000d"
	rules.PutPolicySet(&policypb.PolicySet{Identity: &policypb.PolicyResourceIdentity{Name: "test-resume", Uid: policySetUID}, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_RESUME}, Environments: []*resourcepb.EnvironmentSelector{{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}}}}}}}}})
	rules.PutBinding(&policypb.PolicyBinding{Identity: &policypb.PolicyResourceIdentity{Name: "test-binding"}, Spec: &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identity.UID}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: policySetUID}}}})
	viewResponse, err = rpc.GetEnvironment(ctx, get)
	view = viewResponse.GetEnvironment()
	if err != nil || view.GetActions().GetResumeToken() != token || view.GetActions().GetWakeGeneration() != environment.Spec.WakeGeneration {
		t.Fatalf("granted projection = %v, %v", view, err)
	}
	if _, err := rpc.ResumeEnvironment(ctx, request); err != nil {
		t.Fatalf("granted delegated resume = %v", err)
	}
	rules.DeleteBinding("test-binding")
	viewResponse, err = rpc.GetEnvironment(ctx, get)
	view = viewResponse.GetEnvironment()
	if err != nil || view.GetActions().GetResumeToken() != "" || view.GetActions().GetResumeEligibility() != nil {
		t.Fatalf("revoked projection = %v, %v", view, err)
	}
	if _, err := rpc.ResumeEnvironment(ctx, request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("revoked resume = %v", err)
	}
	policyError = errors.New("test policy watch unavailable")
	viewResponse, err = rpc.GetEnvironment(ctx, get)
	view = viewResponse.GetEnvironment()
	if err != nil || view.GetActions().GetResumeToken() != "" {
		t.Fatalf("self-read during policy failure = %v, %v", view, err)
	}
	if _, err := rpc.ResumeEnvironment(ctx, request); status.Code(err) != codes.Unavailable {
		t.Fatalf("resume during policy failure = %v", err)
	}
}

func TestDelegatedEnvironmentRead(t *testing.T) {
	environment := environmentObject(environmentUID)
	environment.Spec.Identity = &environmentapi.IdentityRef{}
	objects := readerWithEnvironments(t, environment)
	policy := newPolicy(t)
	worker := policy.CreateIdentityAndWait(t, "test-agent")
	identity := policy.CreateIdentityAndWait(t, "test-parent")
	environment.Spec.Identity.UID = worker.UID
	objects.record(t, environment)
	rules := access.NewIndex()
	rules.PutIdentity(identity.UID)
	var policyError error
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: policy.View(),
		EnvironmentRules: rules, PolicyReady: func() error { return policyError },
	})
	if err != nil {
		t.Fatal(err)
	}
	rpc := serveIdentityDiscoveryWithLifecycle(t, policy, objects, runtimeconfig.Catalog{}, manager)
	ctx := delegatedServiceContext(t, peertls.ActionsURI, identity)
	target := &identitypb.EnvironmentTarget{Namespace: environment.Namespace, Name: environment.Name, Uid: string(environment.UID)}
	get := &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}

	check := func(visible bool) {
		t.Helper()
		page, err := rpc.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{Limit: 1})
		if err != nil || (len(page.Items) == 1) != visible || page.GetNextPageToken() != "" {
			t.Fatalf("list visible=%t: %v %v", visible, page, err)
		}
		viewResponse, err := rpc.GetEnvironment(ctx, get)
		view := viewResponse.GetEnvironment()
		if !visible {
			if status.Code(err) != codes.NotFound {
				t.Fatalf("hidden get: %v %v", view, err)
			}
			return
		}
		if err != nil || view.GetUid() != target.Uid || view.GetActions().GetResumeToken() != "" {
			t.Fatalf("read-only get: %v %v", view, err)
		}
	}
	check(false)
	const setUID = "00000000-0000-4000-8000-00000000000d"
	rules.PutBinding(&policypb.PolicyBinding{Identity: &policypb.PolicyResourceIdentity{Name: "test-binding"}, Spec: &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identity.UID}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: setUID}}}})
	selector := &resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{Name: environment.Name, Uid: string(environment.UID)}}
	grant := func(op resourcepb.EnvironmentAccess_Operation) {
		rules.PutPolicySet(&policypb.PolicySet{Identity: &policypb.PolicyResourceIdentity{Name: "test-read", Uid: setUID}, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: []resourcepb.EnvironmentAccess_Operation{op}, Environments: []*resourcepb.EnvironmentSelector{selector}}}}}}})
	}
	grant(resourcepb.EnvironmentAccess_OPERATION_RESUME)
	check(false)
	grant(resourcepb.EnvironmentAccess_OPERATION_READ)
	check(true)
	if _, err := rpc.ResumeEnvironment(ctx, &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: target.GetUid(), ResumeToken: lifecycle.NewResumeToken(target, environment.Spec.WakeGeneration)}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("read-only resume: %v", err)
	}
	policyError = errors.New("watch unavailable")
	check(false)
	policyError = nil
	selector.Environment = &resourcepb.EnvironmentTarget{Name: environment.Name, Uid: "another-uid"}
	grant(resourcepb.EnvironmentAccess_OPERATION_READ)
	check(false)
	selector = &resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Name: worker.Name, Uid: identity.UID}}
	grant(resourcepb.EnvironmentAccess_OPERATION_READ)
	check(false)
	selector.BoundIdentity = &resourcepb.BoundIdentitySelector{Name: worker.Name, Uid: worker.UID}
	grant(resourcepb.EnvironmentAccess_OPERATION_READ)
	check(true)
	rules.DeleteBinding("test-binding")
	check(false)
}

// Suspend and the two settings each follow their own grant.
func TestDelegatedEnvironmentControlFollowsGrants(t *testing.T) {
	environment := environmentObject(environmentUID)
	objects := readerWithEnvironments(t, environment)
	policy := newPolicy(t)
	worker := policy.CreateIdentityAndWait(t, "test-worker")
	identity := policy.CreateIdentityAndWait(t, "test-parent")
	environment.Spec.Identity = &environmentapi.IdentityRef{UID: worker.UID}
	objects.record(t, environment)
	rules := access.NewIndex()
	rules.PutIdentity(identity.UID)
	var policyError error
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: policy.View(),
		EnvironmentRules: rules, PolicyReady: func() error { return policyError },
	})
	if err != nil {
		t.Fatal(err)
	}
	rpc := serveIdentityDiscoveryWithLifecycle(t, policy, objects, runtimeconfig.Catalog{}, manager)
	ctx := delegatedServiceContext(t, peertls.ActionsURI, identity)
	suspend := &environmentpb.SuspendEnvironmentRequest{EnvironmentUid: environmentUID}
	wake := &environmentpb.SetEnvironmentWakeOnSendRequest{EnvironmentUid: environmentUID, WakeOnSend: true}
	idle := &environmentpb.SetEnvironmentIdleSuspendRequest{EnvironmentUid: environmentUID, IdleSuspendAfter: durationpb.New(2 * time.Minute)}
	expect := func(suspendWant, settingsWant codes.Code) {
		t.Helper()
		_, suspendErr := rpc.SuspendEnvironment(ctx, suspend)
		_, wakeErr := rpc.SetEnvironmentWakeOnSend(ctx, wake)
		_, idleErr := rpc.SetEnvironmentIdleSuspend(ctx, idle)
		if status.Code(suspendErr) != suspendWant || status.Code(wakeErr) != settingsWant || status.Code(idleErr) != settingsWant {
			t.Fatalf("suspend, wake-on-send and idle suspend = %v, %v, %v; want %v, %v, %v", suspendErr, wakeErr, idleErr, suspendWant, settingsWant, settingsWant)
		}
	}
	expect(codes.NotFound, codes.NotFound)
	const setUID = "00000000-0000-4000-8000-00000000000d"
	rules.PutBinding(&policypb.PolicyBinding{Identity: &policypb.PolicyResourceIdentity{Name: "test-binding"}, Spec: &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identity.UID}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: setUID}}}})
	grant := func(ops ...resourcepb.EnvironmentAccess_Operation) {
		selector := &resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{Name: environment.Name, Uid: environmentUID}}
		rules.PutPolicySet(&policypb.PolicySet{Identity: &policypb.PolicyResourceIdentity{Name: "test-environment-control", Uid: setUID}, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: ops, Environments: []*resourcepb.EnvironmentSelector{selector}}}}}}})
	}
	grant(resourcepb.EnvironmentAccess_OPERATION_RESUME)
	expect(codes.NotFound, codes.NotFound)
	grant(resourcepb.EnvironmentAccess_OPERATION_READ)
	expect(codes.PermissionDenied, codes.PermissionDenied)
	grant(resourcepb.EnvironmentAccess_OPERATION_SUSPEND, resourcepb.EnvironmentAccess_OPERATION_CONFIGURE)
	policyError = errors.New("test policy watch unavailable")
	expect(codes.Unavailable, codes.Unavailable)
	policyError = nil
	grant(resourcepb.EnvironmentAccess_OPERATION_READ, resourcepb.EnvironmentAccess_OPERATION_CONFIGURE)
	expect(codes.PermissionDenied, codes.OK)
	grant(resourcepb.EnvironmentAccess_OPERATION_READ, resourcepb.EnvironmentAccess_OPERATION_SUSPEND)
	expect(codes.OK, codes.PermissionDenied)
	stored := objects.environment(t, environment.Name)
	if stored.Spec.Running || !stored.Spec.WakeOnSend || stored.Spec.IdleSuspendAfter == nil || stored.Spec.IdleSuspendAfter.Duration != 2*time.Minute {
		t.Fatalf("granted changes stored as %+v", stored.Spec)
	}
}

func TestGrantBackedCreateAndDeleteReuseOnlyOwnFreeVolumes(t *testing.T) {
	ctx := t.Context()
	objects := readerWithEnvironments(t)
	policy := newPolicy(t)
	ownerWorkload := workloadauthtesting.NewWorkload(t, watchAPI, policy, discoveryNamespace, "test-launch-owner")
	owner := ownerWorkload.Identity
	peer := policy.CreateIdentityAndWait(t, "test-launch-peer")
	rules := access.NewIndex()
	const setUID = "00000000-0000-4000-8000-00000000000d"
	rules.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-create-delete", Uid: setUID},
		Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{
			Environment: &resourcepb.EnvironmentAccess{
				Operations: []resourcepb.EnvironmentAccess_Operation{
					resourcepb.EnvironmentAccess_OPERATION_CREATE, resourcepb.EnvironmentAccess_OPERATION_DELETE,
				},
				Environments: []*resourcepb.EnvironmentSelector{{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}}},
			},
		}}}},
	})
	for _, id := range []auth.Identity{owner, peer} {
		rules.PutIdentity(id.UID)
		rules.PutBinding(&policypb.PolicyBinding{
			Identity: &policypb.PolicyResourceIdentity{Name: "test-launch-binding-" + id.Name},
			Spec: &resourcepb.PolicyBindingSpec{
				Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: id.UID}}},
				PolicySetRefs: []*resourcepb.SetReference{{Uid: setUID}},
			},
		})
	}
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: policy.View(),
		EnvironmentRules: rules, PolicyReady: func() error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	methods, err := fixtureCallers().Methods(ownerWorkload.SVIDResolver(t, []string{discoveryNamespace}, policy.View()))
	if err != nil {
		t.Fatal(err)
	}
	methods, err = methods.WithServiceDelegation([]string{
		environmentpb.EnvironmentService_CreateEnvironment_FullMethodName,
		environmentpb.EnvironmentService_DeleteEnvironment_FullMethodName,
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
	}, []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, policy.View())
	if err != nil {
		t.Fatal(err)
	}
	startRPC := func(idle time.Duration) environmentpb.EnvironmentServiceClient {
		t.Helper()
		service, err := New(discoveryNamespace, objects.objects, policy.View(), runtimeconfig.Catalog{}, manager,
			objects.options(Options{Claims: environmentclaims.Disabled(), GrantedCreateIdleSuspendAfter: idle}))
		if err != nil {
			t.Fatal(err)
		}
		return environmentpb.NewEnvironmentServiceClient(grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
			environmentpb.RegisterEnvironmentServiceServer(server, service)
		}, peertls.ActionsURI, ownerWorkload.URI))
	}
	const idle = 7 * time.Minute
	rpc := startRPC(idle)
	unconfigured := startRPC(0)
	asOwner := grpcmethods.Caller(ctx, ownerWorkload.URI)
	asPeer := delegatedServiceContext(t, peertls.ActionsURI, peer)
	spec := recordstoretesting.NewPodSpec(t, objects.rows, discoveryNamespace, owner.UID)
	request := &environmentpb.CreateEnvironmentRequest{Name: "test-own-launch", ActingIdentityUid: owner.UID, Spec: spec}

	rejectCreate := func(rpc environmentpb.EnvironmentServiceClient, caller context.Context, req *environmentpb.CreateEnvironmentRequest, want codes.Code) {
		t.Helper()
		if _, err := rpc.CreateEnvironment(caller, req); status.Code(err) != want {
			t.Fatalf("create %s = %v, want %s", req.GetName(), err, want)
		}
		if _, err := objects.rows.Get(ctx, types.NamespacedName{Namespace: discoveryNamespace, Name: req.GetName()}); !errors.Is(err, recordstore.ErrNotFound) {
			t.Fatalf("denied create left an Environment: %v", err)
		}
	}
	rejectCreate(unconfigured, asOwner, request, codes.FailedPrecondition)
	asOther := proto.CloneOf(request)
	asOther.ActingIdentityUid = peer.UID
	rejectCreate(rpc, asOwner, asOther, codes.PermissionDenied)
	vm := proto.CloneOf(request)
	vm.Spec.Backend = &environmentpb.EnvironmentSpec_KubernetesVm{KubernetesVm: &environmentpb.KubernetesVm{}}
	rejectCreate(rpc, asOwner, vm, codes.PermissionDenied)
	withPreset := proto.CloneOf(request)
	withPreset.Preset = new("test-preset")
	rejectCreate(rpc, asOwner, withPreset, codes.PermissionDenied)
	withIdle := proto.CloneOf(request)
	withIdle.IdleSuspendAfter = durationpb.New(90 * time.Minute)
	rejectCreate(rpc, asOwner, withIdle, codes.PermissionDenied)
	withWake := proto.CloneOf(request)
	withWake.WakeOnSend = true
	rejectCreate(rpc, asOwner, withWake, codes.PermissionDenied)
	withUnknownResources := proto.CloneOf(request)
	withUnknownResources.Spec.GetKubernetesPod().Resources.ProtoReflect().SetUnknown([]byte{0x78, 1})
	rejectCreate(rpc, asOwner, withUnknownResources, codes.PermissionDenied)
	crossVolumes := proto.CloneOf(request)
	crossVolumes.Spec.Workspace = recordstoretesting.NewPodSpec(t, objects.rows, discoveryNamespace, peer.UID).GetWorkspace()
	rejectCreate(rpc, asOwner, crossVolumes, codes.PermissionDenied)

	// The valid create reuses the same harness store attempted above, so the refused
	// foreign workspace must not have reserved it.
	first, err := rpc.CreateEnvironment(asOwner, request)
	if err != nil {
		t.Fatal(err)
	}
	// A retry on an unconfigured replica still resolves the original receipt.
	retry, err := unconfigured.CreateEnvironment(asOwner, request)
	if err != nil || retry.GetUid() != first.GetUid() {
		t.Fatalf("direct Identity retry = %v, %v; first = %v", retry, err, first)
	}

	row := objects.environment(t, request.GetName())
	if first.GetUid() != string(row.UID) || row.Spec.Identity.UID != owner.UID {
		t.Fatalf("created %v with binding %+v", first, row.Spec.Identity)
	}
	if row.Spec.IdleSuspendAfter == nil || row.Spec.IdleSuspendAfter.Duration != idle || row.Spec.WakeOnSend {
		t.Fatalf("created idle suspend = %v, wake on send = %v", row.Spec.IdleSuspendAfter, row.Spec.WakeOnSend)
	}
	busy := proto.CloneOf(request)
	busy.Name = "test-busy-launch"
	busy.Spec.HarnessStoreUid = recordstoretesting.NewPodSpec(t, objects.rows, discoveryNamespace, owner.UID).GetHarnessStoreUid()
	rejectCreate(rpc, asOwner, busy, codes.PermissionDenied)
	if attachment, deleting, err := objects.rows.VolumeReservation(ctx, uuid.MustParse(busy.Spec.HarnessStoreUid)); err != nil || attachment != "" || deleting {
		t.Fatalf("denied busy attachment reserved its free harness store: (%q, %v, %v)", attachment, deleting, err)
	}

	del := &environmentpb.DeleteEnvironmentRequest{EnvironmentUid: first.GetUid()}
	if _, err := rpc.GetEnvironment(asPeer, &environmentpb.GetEnvironmentRequest{EnvironmentUid: first.GetUid()}); status.Code(err) != codes.NotFound {
		t.Fatalf("peer fetched the owner's readiness: %v", err)
	}
	if _, err := rpc.DeleteEnvironment(asPeer, del); status.Code(err) != codes.NotFound {
		t.Fatalf("peer delete = %v, want NotFound", err)
	}
	rules.DeleteBinding("test-launch-binding-" + peer.Name)
	noGrant := proto.CloneOf(request)
	noGrant.ActingIdentityUid = peer.UID
	if _, err := rpc.CreateEnvironment(asPeer, noGrant); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("create without a grant at an occupied name: %v", err)
	}
	noGrant.Name = "test-unoccupied-name"
	rejectCreate(rpc, asPeer, noGrant, codes.PermissionDenied)
	// Record the controller's idle-suspend observation without waiting out its timer.
	row.Status.OperatingMode = environmentapi.OperatingModeSuspended
	row.Status.SuspendedBy = new(observedstate.SuspendedByIdle)
	row.Status.SuspendedAtWakeGeneration = new(row.Spec.WakeGeneration)
	if err := objects.rows.WriteStatus(ctx, row); err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.DeleteEnvironment(asOwner, del); err != nil {
		t.Fatalf("owner delete: %v", err)
	}
	row = objects.environment(t, request.GetName())
	if row.DeletionTimestamp == nil {
		t.Fatal("delete did not start teardown")
	}
	// Complete the controller's teardown step so its transaction releases the Volumes.
	if err := objects.rows.Remove(ctx, row); err != nil {
		t.Fatal(err)
	}
	second, err := rpc.CreateEnvironment(delegatedServiceContext(t, peertls.ActionsURI, owner), request)
	if err != nil || second.GetUid() == "" || second.GetUid() == first.GetUid() {
		t.Fatalf("recreate with the same Volumes = %v, %v, first was %s", second, err, first.GetUid())
	}
	if row := objects.environment(t, request.GetName()); row.Spec.IdleSuspendAfter == nil || row.Spec.IdleSuspendAfter.Duration != idle {
		t.Fatalf("delegated create idle suspend = %v, want %v", row.Spec.IdleSuspendAfter, idle)
	}
}
