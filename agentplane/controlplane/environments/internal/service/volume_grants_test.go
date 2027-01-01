package service

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestVolumeGrantIsScopedToOperationOwnerAndPool(t *testing.T) {
	ctx := t.Context()
	objects := baseReader(t)
	objects = objects.reading(claimServer{objects.objects})
	policy := newPolicy(t)
	workload := workloadauthtesting.NewWorkload(t, watchAPI, policy, discoveryNamespace, "test-volume-grant")
	owner := workload.Identity
	peer := policy.CreateIdentityAndWait(t, "test-volume-grant-peer")

	rules := access.NewIndex()
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: policy.View(),
		EnvironmentRules: rules, PolicyReady: func() error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(discoveryNamespace, objects.objects, policy.View(), runtimeconfig.Catalog{}, manager,
		objects.options(Options{Claims: environmentclaims.Disabled()}))
	if err != nil {
		t.Fatal(err)
	}
	methods, err := fixtureCallers().Methods(workload.SVIDResolver(t, []string{discoveryNamespace}, policy.View()))
	if err != nil {
		t.Fatal(err)
	}
	methods, err = methods.WithServiceDelegation([]string{
		pb.EnvironmentService_CreateVolume_FullMethodName,
		pb.EnvironmentService_DeleteVolume_FullMethodName,
		// Even if these reads admit delegation, the Volume grant must not authorize them.
		pb.EnvironmentService_GetVolume_FullMethodName,
		pb.EnvironmentService_ListVolumes_FullMethodName,
	}, []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, policy.View())
	if err != nil {
		t.Fatal(err)
	}
	rpc := pb.NewEnvironmentServiceClient(grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		pb.RegisterEnvironmentServiceServer(server, service)
	}, peertls.ActionsURI, workload.URI))
	admin := grpcmethods.Caller(ctx, peertls.ActionsURI)
	direct := grpcmethods.Caller(ctx, workload.URI)
	delegated := delegatedServiceContext(t, peertls.ActionsURI, owner)
	pool := createVolumePool(t, rpc, "test-volume-grant-class")
	otherPool := createVolumePool(t, rpc, "test-volume-grant-other-class")
	setUID := uuid.NewString()
	rules.PutIdentity(owner.UID)
	rules.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-volume-grant-binding"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: owner.UID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: setUID}},
		},
	})
	setOperations := func(ops ...resourcepb.VolumeAccess_Operation) {
		rules.PutPolicySet(&policypb.PolicySet{
			Identity: &policypb.PolicyResourceIdentity{Name: "test-volume-grant-set", Uid: setUID},
			Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Volume{
				Volume: &resourcepb.VolumeAccess{Operations: ops, PoolUids: []string{pool}},
			}}}},
		})
	}
	setOperations(resourcepb.VolumeAccess_OPERATION_CREATE)
	request := func(identity, pool string) *pb.CreateVolumeRequest {
		return &pb.CreateVolumeRequest{
			Uid: uuid.NewString(), IdentityUid: identity, PoolUid: pool, CapacityBytes: 1 << 30,
			Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
			Layout:  volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
		}
	}
	denyCreate := func(caller context.Context, req *pb.CreateVolumeRequest) {
		t.Helper()
		if _, err := rpc.CreateVolume(caller, req); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("create %s in pool %s for %s: %v", req.GetUid(), req.GetPoolUid(), req.GetIdentityUid(), err)
		}
		if _, _, err := objects.rows.Volume(ctx, uuid.MustParse(req.GetUid())); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("denied create left a Volume: %v", err)
		}
	}
	denyCreate(direct, request(peer.UID, pool))
	denyCreate(delegated, request(owner.UID, otherPool))
	unknown := request(owner.UID, pool)
	unknown.ProtoReflect().SetUnknown([]byte{0x78, 1})
	denyCreate(delegated, unknown)
	own, err := rpc.CreateVolume(direct, request(owner.UID, pool))
	if err != nil {
		t.Fatal(err)
	}
	uid := own.GetVolume().GetUid()
	remove := &pb.DeleteVolumeRequest{Uid: uid}
	if _, err := rpc.DeleteVolume(delegated, remove); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("delete with create-only grant: %v", err)
	}
	if _, err := rpc.GetVolume(delegated, &pb.GetVolumeRequest{Uid: uid}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("delegated get with a Volume grant: %v", err)
	}
	if _, err := rpc.ListVolumes(delegated, &pb.ListVolumesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("delegated list with a Volume grant: %v", err)
	}
	stream, err := rpc.WatchVolumes(direct, &pb.WatchVolumesRequest{})
	if err == nil {
		_, err = stream.Recv()
	}
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("direct workload reached the service-only Volume watch: %v", err)
	}

	setOperations(resourcepb.VolumeAccess_OPERATION_CREATE, resourcepb.VolumeAccess_OPERATION_DELETE)
	for _, req := range []*pb.CreateVolumeRequest{request(peer.UID, pool), request(owner.UID, otherPool)} {
		if _, err := rpc.CreateVolume(admin, req); err != nil {
			t.Fatal(err)
		}
		if _, err := rpc.DeleteVolume(delegated, &pb.DeleteVolumeRequest{Uid: req.GetUid()}); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("delete %s in pool %s for %s: %v", req.GetUid(), req.GetPoolUid(), req.GetIdentityUid(), err)
		}
		if _, deleting, err := objects.rows.VolumeReservation(ctx, uuid.MustParse(req.GetUid())); err != nil || deleting {
			t.Fatalf("denied delete changed the Volume: deleting %v, error %v", deleting, err)
		}
	}

	harness := request(owner.UID, pool)
	harness.Purpose = volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE
	if _, err := rpc.CreateVolume(delegated, harness); err != nil {
		t.Fatalf("delegated create: %v", err)
	}
	env, err := rpc.CreateEnvironment(admin, &pb.CreateEnvironmentRequest{
		Name: "test-volume-grant-environment", ActingIdentityUid: owner.UID, Spec: recordstoretesting.PodSpec(uid, harness.GetUid()),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.DeleteVolume(direct, remove); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("grant bypassed the attachment guard: %v", err)
	}
	completeTeardown := func(name, uid string) {
		t.Helper()
		row := objects.environment(t, name)
		if string(row.UID) != uid {
			t.Fatalf("unexpected Environment row: %v", row.UID)
		}
		// Advance the teardown in the recordstore; this fixture has no Environment controller.
		if err := objects.rows.RequestDeletion(ctx, row); err != nil {
			t.Fatal(err)
		}
		if err := objects.rows.Remove(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	completeTeardown("test-volume-grant-environment", env.GetUid())
	if _, err := rpc.DeleteVolume(delegated, remove); err != nil {
		t.Fatalf("delegated delete: %v", err)
	}
	// Pause the authorized delete at its PVC read. While it waits, attach the
	// Volume, transfer it to another Identity with the Environment, and detach it.
	transfer, err := rpc.CreateVolume(direct, request(owner.UID, pool))
	if err != nil {
		t.Fatal(err)
	}
	pause := &pausedVolumePageClaim{
		WithWatch: objects.objects, name: transfer.GetVolume().GetKubernetes().GetClaimName(),
		entered: make(chan struct{}, 1), release: make(chan struct{}),
	}
	deletingService, err := New(discoveryNamespace, pause, policy.View(), runtimeconfig.Catalog{}, manager,
		objects.options(Options{Claims: environmentclaims.Disabled()}))
	if err != nil {
		t.Fatal(err)
	}
	deletingRPC := pb.NewEnvironmentServiceClient(grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		pb.RegisterEnvironmentServiceServer(server, deletingService)
	}, peertls.ActionsURI, workload.URI))
	waitCtx, cancel := context.WithTimeout(direct, 15*time.Second)
	defer cancel()
	transferUID := transfer.GetVolume().GetUid()
	deleted := make(chan error, 1)
	go func() {
		_, err := deletingRPC.DeleteVolume(waitCtx, &pb.DeleteVolumeRequest{Uid: transferUID})
		deleted <- err
	}()
	channeltest.Receive(t, waitCtx, pause.entered, "delete reaches the PVC before the reservation")
	const target = "test-volume-grant-transfer"
	env, err = rpc.CreateEnvironment(admin, &pb.CreateEnvironmentRequest{
		Name: target, ActingIdentityUid: owner.UID, Spec: recordstoretesting.PodSpec(transferUID, harness.GetUid()),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.SetEnvironmentIdentity(admin, &pb.SetEnvironmentIdentityRequest{
		EnvironmentUid: env.GetUid(), ActingIdentityUid: &peer.UID,
	}); err != nil {
		t.Fatal(err)
	}
	completeTeardown(target, env.GetUid())
	close(pause.release)
	if err := channeltest.Receive(t, waitCtx, deleted, "stale-owner delete result"); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("stale-owner deletion = %v; want PermissionDenied", err)
	}
	got, err := rpc.GetVolume(admin, &pb.GetVolumeRequest{Uid: transferUID})
	if err != nil || got.GetVolume().GetIdentityUid() != peer.UID || got.GetVolume().GetDeleting() ||
		got.GetVolume().GetKubernetes().GetClaimUid() != transfer.GetVolume().GetKubernetes().GetClaimUid() ||
		got.GetVolume().GetKubernetes().GetState() != pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_BOUND {
		t.Fatalf("stale-owner deletion changed the transferred Volume: %v, %v", got, err)
	}

	rules.DeleteBinding("test-volume-grant-binding")
	denyCreate(direct, request(owner.UID, pool))
}
