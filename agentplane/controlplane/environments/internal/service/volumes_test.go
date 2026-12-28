package service

import (
	"context"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/volumebacking"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The fake API server does not assign UIDs or run a PV controller.
type claimServer struct{ client.WithWatch }

func (c claimServer) Create(ctx context.Context, o client.Object, opts ...client.CreateOption) error {
	if pvc, ok := o.(*corev1.PersistentVolumeClaim); ok {
		pvc.UID = types.UID(uuid.NewString())
		pvc.Status.Phase = corev1.ClaimBound
	}
	return c.WithWatch.Create(ctx, o, opts...)
}

func createVolumePool(t *testing.T, rpc pb.EnvironmentServiceClient, class string) string {
	t.Helper()
	req := testPool("pool-"+uuid.NewString(), nil)
	req.Spec.GetKubernetes().StorageClass = class
	p, err := rpc.CreateStoragePool(serviceContext(t, peertls.ActionsURI), req)
	if err != nil {
		t.Fatal(err)
	}
	return p.Pool.Uid
}

func TestVolumeManagerOnlyHasUnaryVolumeAccess(t *testing.T) {
	objects := baseReader(t)
	const manager = peertls.AppURI
	s := newService(t, newPolicy(t), objects.reading(claimServer{objects.objects}), runtimeconfig.Catalog{}, Options{
		Claims: environmentclaims.Disabled(), ServiceManagers: sets.New(manager), VolumeManagers: sets.New(peertls.ActionsURI),
	})
	methods, err := (Callers{Managers: []string{manager}, VolumeManagers: []string{peertls.ActionsURI}}).Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	rpc := pb.NewEnvironmentServiceClient(serveFixture(t, methods, func(server *grpc.Server) { pb.RegisterEnvironmentServiceServer(server, s) }))
	pool, err := rpc.CreateStoragePool(serviceContext(t, manager), testPool("test-pool", nil))
	if err != nil {
		t.Fatal(err)
	}
	ctx := serviceContext(t, peertls.ActionsURI)
	r := &pb.CreateVolumeRequest{
		Uid:     uuid.NewString(),
		Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		Layout:  volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
		PoolUid: pool.Pool.Uid, CapacityBytes: 1<<30 + 1,
	}
	for range 2 {
		if _, err := rpc.CreateVolume(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := rpc.GetVolume(ctx, &pb.GetVolumeRequest{Uid: r.Uid}); err != nil || got.Volume.CapacityBytes != r.CapacityBytes {
		t.Fatalf("get volume = %v, %v", got, err)
	}
	if got, err := rpc.ListVolumes(ctx, &pb.ListVolumesRequest{}); err != nil || len(got.Volumes) != 1 {
		t.Fatalf("list volumes = %v, %v", got, err)
	}
	denied := func(method string, err error) {
		t.Helper()
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("%s: want permission denied, got %v", method, err)
		}
	}
	stream, err := rpc.WatchVolumes(ctx, &pb.WatchVolumesRequest{})
	if err == nil {
		_, err = stream.Recv()
	}
	denied("watch volumes", err)
	_, err = rpc.CreateStoragePool(ctx, testPool("blocked", nil))
	denied("create pool", err)
	_, err = rpc.ListStoragePools(ctx, &pb.ListStoragePoolsRequest{})
	denied("list pools", err)
	_, err = rpc.CreateEnvironment(ctx, &pb.CreateEnvironmentRequest{Name: "blocked", WorkspaceVolumeUid: r.Uid})
	denied("attach volume", err)
	_, err = rpc.DeleteEnvironment(ctx, &pb.DeleteEnvironmentRequest{EnvironmentUid: uuid.NewString()})
	denied("delete environment", err)
	if _, err := rpc.DeleteVolume(ctx, &pb.DeleteVolumeRequest{Uid: r.Uid}); err != nil {
		t.Fatal(err)
	}
}

func TestCreateVolumeRejectsUnspecifiedAndUnknownEnums(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscovery(t, objects.reading(claimServer{objects.objects}), runtimeconfig.Catalog{})
	ctx := serviceContext(t, peertls.ActionsURI)
	pool := createVolumePool(t, rpc, "ssd")
	for _, value := range []int32{0, 99} {
		r := &pb.CreateVolumeRequest{
			Uid: uuid.NewString(), PoolUid: pool, CapacityBytes: 1 << 30,
			Purpose: volumepb.VolumePurpose(value), Layout: volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
		}
		if _, err := rpc.CreateVolume(ctx, r); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("purpose %d: %v", value, err)
		}
		r.Purpose = volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE
		r.Layout = volumepb.VolumeLayout(value)
		if _, err := rpc.CreateVolume(ctx, r); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("layout %d: %v", value, err)
		}
	}
}

func TestPooledVolumeLauncher(t *testing.T) {
	ctx := t.Context()
	objects := readerWithEnvironments(t)
	layout := templatespec.VolumeLayout{Type: templatespec.DirectoryTree}
	spec := &templatespec.EnvironmentTemplateSpec{
		Pod: &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "runner", VolumeMounts: []corev1.VolumeMount{{Name: "work", MountPath: "/work"}},
		}}}},
		StateVolume:     templatespec.StateVolume{Name: "state", Layout: layout},
		WorkspaceVolume: &templatespec.WorkspaceVolume{Name: "work", Layout: layout},
	}
	if _, err := objects.rows.CreateTemplate(ctx, "pod", spec, nil); err != nil {
		t.Fatal(err)
	}
	policy := newPolicy(t)
	actor := policy.CreateIdentityAndWait(t, "actor")
	caller := policy.CreateIdentityAndWait(t, "caller")
	s := newService(t, policy, objects, runtimeconfig.Catalog{}, Options{
		Claims: environmentclaims.Disabled(), ServiceManagers: sets.New(peertls.ActionsURI),
		ServiceLaunchers:      sets.New(peertls.RuntimeProxyURI, peertls.AppURI),
		PooledVolumeLaunchers: sets.New(peertls.RuntimeProxyURI),
	})
	callers := fixtureCallers()
	callers.Launchers = append(callers.Launchers, peertls.AppURI)
	methods, err := callers.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	rpc := pb.NewEnvironmentServiceClient(serveFixture(t, methods, func(server *grpc.Server) { pb.RegisterEnvironmentServiceServer(server, s) }))
	pool := uuid.MustParse(createVolumePool(t, rpc, "ssd-retain"))
	volume := func(purpose volumepb.VolumePurpose, poolUID uuid.UUID) string {
		t.Helper()
		v, err := objects.rows.CreateVolume(ctx, recordstore.Volume{
			UID: uuid.New(), Purpose: purpose, PoolUID: poolUID, Layout: layout,
			Kubernetes: recordstore.KubernetesVolume{StorageClass: "ssd-retain"}, CapacityBytes: 1 << 30,
		})
		if err != nil {
			t.Fatal(err)
		}
		pin := recordstore.ClaimPin{Namespace: discoveryNamespace, Name: "claim-" + v.UID.String(), UID: uuid.NewString()}
		if err := objects.rows.PinClaim(ctx, v.UID, pin); err != nil {
			t.Fatal(err)
		}
		return v.UID.String()
	}
	launch := serviceContext(t, peertls.RuntimeProxyURI)
	req := &pb.CreateEnvironmentRequest{
		Name: "paired", Template: "pod", ActingIdentityUid: actor.UID,
		LaunchOrigin:    &pb.EnvironmentLaunchOrigin{CallerIdentity: &identitypb.Identity{Uid: caller.UID}, ActionGroup: "orchestration_v1"},
		HarnessStoreUid: volume(volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, pool), WorkspaceVolumeUid: volume(volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, pool),
	}
	if _, err := rpc.CreateEnvironment(serviceContext(t, peertls.AppURI), req); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ordinary launcher: %v", err)
	}
	if _, err := rpc.GetVolume(launch, &pb.GetVolumeRequest{Uid: req.HarnessStoreUid}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("launcher gained Volume access: %v", err)
	}
	reject := func(r *pb.CreateEnvironmentRequest, want codes.Code) {
		t.Helper()
		if _, err := rpc.CreateEnvironment(launch, r); status.Code(err) != want {
			t.Fatalf("create %v: got %v, want %v", r, err, want)
		}
	}
	account := proto.CloneOf(req)
	account.LaunchOrigin.CallerIdentity = nil
	account.LaunchOrigin.Caller = &identitypb.ServiceAccount{Namespace: discoveryNamespace, Name: "legacy"}
	reject(account, codes.PermissionDenied)
	for _, uid := range []string{"", uuid.Nil.String(), "{" + req.WorkspaceVolumeUid + "}", req.HarnessStoreUid} {
		bad := proto.CloneOf(req)
		bad.WorkspaceVolumeUid = uid
		reject(bad, codes.InvalidArgument)
	}
	// State is reserved first. Each failed workspace must roll back the
	// Environment and that reservation, so the next create can still succeed.
	legacy := volume(volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, uuid.Nil)
	for _, uid := range []string{legacy, uuid.NewString(), volume(volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, pool)} {
		bad := proto.CloneOf(req)
		bad.WorkspaceVolumeUid = uid
		reject(bad, codes.FailedPrecondition)
	}
	created, err := rpc.CreateEnvironment(launch, req)
	if err != nil {
		t.Fatal(err)
	}
	got := objects.environment(t, req.Name)
	if got.Spec.HarnessStoreUID != req.HarnessStoreUid || got.Spec.WorkspaceVolumeUID != req.WorkspaceVolumeUid {
		t.Fatalf("stored wrong pair: %v", got.Spec)
	}
	if retry, err := rpc.CreateEnvironment(launch, req); err != nil || retry.GetUid() != created.Uid {
		t.Fatalf("retry: %v, %v", retry, err)
	}
	changed := proto.CloneOf(req)
	changed.WorkspaceVolumeUid = uuid.NewString()
	reject(changed, codes.AlreadyExists)
	changed = proto.CloneOf(req)
	changed.HarnessStoreUid = uuid.NewString()
	reject(changed, codes.AlreadyExists)
	other := proto.CloneOf(req)
	other.Name = "second"
	reject(other, codes.FailedPrecondition)

	// A direct manager can still attach just one unpooled Volume.
	other.LaunchOrigin = nil
	other.WorkspaceVolumeUid = legacy
	other.HarnessStoreUid = ""
	if _, err := rpc.CreateEnvironment(serviceContext(t, peertls.ActionsURI), other); err != nil {
		t.Fatalf("direct manager: %v", err)
	}
}

func TestIndependentVolumeClasses(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscovery(t, objects.reading(claimServer{objects.objects}), runtimeconfig.Catalog{})
	ctx := serviceContext(t, peertls.ActionsURI)
	launcher := serviceContext(t, peertls.RuntimeProxyURI)
	for _, tt := range []struct {
		purpose volumepb.VolumePurpose
		layout  volumepb.VolumeLayout
		class   string
		mode    corev1.PersistentVolumeMode
		size    int64
	}{
		{volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, volumepb.VolumeLayout_VOLUME_LAYOUT_BLOCK_FILESYSTEM, "piraeus-hdd-local", corev1.PersistentVolumeBlock, 100 << 30},
		{volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, volumepb.VolumeLayout_VOLUME_LAYOUT_RAW_DISK_IMAGE, "piraeus-ssd-local", corev1.PersistentVolumeFilesystem, 10 << 30},
	} {
		r := &pb.CreateVolumeRequest{Uid: uuid.NewString(), Purpose: tt.purpose, Layout: tt.layout, PoolUid: createVolumePool(t, rpc, tt.class), CapacityBytes: tt.size}
		if _, err := rpc.CreateVolume(launcher, r); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("launcher create: %v", err)
		}
		gotResponse, err := rpc.CreateVolume(ctx, r)
		got := gotResponse.GetVolume()
		if err != nil {
			t.Fatal(err)
		}
		if got.GetLayout() != r.Layout || got.GetPurpose() != r.Purpose || got.GetKubernetes().GetNamespace() != discoveryNamespace {
			t.Fatalf("inventory mismatch: %v", got)
		}
		var pvc corev1.PersistentVolumeClaim
		if err := objects.objects.Get(ctx, client.ObjectKey{Namespace: discoveryNamespace, Name: got.GetKubernetes().GetClaimName()}, &pvc); err != nil {
			t.Fatal(err)
		}
		if *pvc.Spec.StorageClassName != tt.class || *pvc.Spec.VolumeMode != tt.mode || pvc.Spec.Resources.Requests.Storage().Value() != tt.size || got.GetKubernetes().GetClaimUid() != string(pvc.UID) {
			t.Fatal(pvc.Spec)
		}
		retryResponse, err := rpc.CreateVolume(ctx, r)
		retry := retryResponse.GetVolume()
		if err != nil || retry.GetKubernetes().GetClaimUid() != got.GetKubernetes().GetClaimUid() {
			t.Fatalf("retry %v %v", retry, err)
		}
		del := &pb.DeleteVolumeRequest{Uid: r.Uid}
		if _, err := rpc.DeleteVolume(launcher, del); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("launcher delete: %v", err)
		}
		if tt.purpose == volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE {
			if err := objects.objects.Delete(ctx, &pvc); err != nil {
				t.Fatal(err)
			}
			pvc.ResourceVersion = ""
			pvc.UID = "replacement"
			if err := objects.objects.Create(ctx, &pvc); err != nil {
				t.Fatal(err)
			}
			if _, err := rpc.DeleteVolume(ctx, del); status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("replacement delete: %v", err)
			}
			continue
		}
		if _, err := rpc.DeleteVolume(ctx, del); err != nil {
			t.Fatal(err)
		}
		if _, err := rpc.GetVolume(ctx, &pb.GetVolumeRequest{Uid: r.Uid}); status.Code(err) != codes.NotFound {
			t.Fatalf("after delete: %v", err)
		}
		if _, err := rpc.CreateVolume(ctx, r); status.Code(err) != codes.AlreadyExists {
			t.Fatalf("late retry: %v", err)
		}
	}
	list, err := rpc.ListVolumes(ctx, &pb.ListVolumesRequest{})
	if err != nil || len(list.Volumes) != 1 || list.Volumes[0].GetKubernetes().GetState() != pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_REPLACED {
		t.Fatalf("remaining: %v %v", list, err)
	}
}

// Simulate the protection controller releasing its finalizer just after the
// first read observes the terminating claim.
type protectedClaimServer struct{ claimServer }

func (c protectedClaimServer) Get(ctx context.Context, key client.ObjectKey, o client.Object, opts ...client.GetOption) error {
	if err := c.WithWatch.Get(ctx, key, o, opts...); err != nil {
		return err
	}
	if pvc, ok := o.(*corev1.PersistentVolumeClaim); ok && pvc.DeletionTimestamp != nil {
		released := pvc.DeepCopy()
		released.Finalizers = nil
		return c.WithWatch.Update(ctx, released)
	}
	return nil
}

func TestDeleteVolumeWaitsForClaimProtection(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscovery(t, objects.reading(protectedClaimServer{claimServer{objects.objects}}), runtimeconfig.Catalog{})
	ctx := serviceContext(t, peertls.ActionsURI)
	r := &pb.CreateVolumeRequest{
		Uid:     uuid.NewString(),
		Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		Layout:  volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
		PoolUid: createVolumePool(t, rpc, "ssd"), CapacityBytes: 1 << 30,
	}
	volumeResponse, err := rpc.CreateVolume(ctx, r)
	volume := volumeResponse.GetVolume()
	if err != nil {
		t.Fatal(err)
	}
	var pvc corev1.PersistentVolumeClaim
	if err := objects.objects.Get(ctx, client.ObjectKey{Namespace: discoveryNamespace, Name: volume.GetKubernetes().GetClaimName()}, &pvc); err != nil {
		t.Fatal(err)
	}
	pvc.Finalizers = []string{"kubernetes.io/pvc-protection"}
	if err := objects.objects.Update(ctx, &pvc); err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.DeleteVolume(ctx, &pb.DeleteVolumeRequest{Uid: r.Uid}); err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.GetVolume(ctx, &pb.GetVolumeRequest{Uid: r.Uid}); status.Code(err) != codes.NotFound {
		t.Fatalf("after removal: %v", err)
	}
}

type lostReply struct{ claimServer }

func (c lostReply) Create(ctx context.Context, o client.Object, opts ...client.CreateOption) error {
	if err := c.claimServer.Create(ctx, o, opts...); err != nil {
		return err
	}
	return context.DeadlineExceeded
}

func TestVolumeRecoveryRequiresOriginalAllocation(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscovery(t, objects.reading(lostReply{claimServer{objects.objects}}), runtimeconfig.Catalog{})
	ctx := serviceContext(t, peertls.ActionsURI)
	for _, foreign := range []bool{false, true} {
		r := &pb.CreateVolumeRequest{
			Uid:     uuid.NewString(),
			Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE,
			Layout:  volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
			PoolUid: createVolumePool(t, rpc, "ssd"), CapacityBytes: 1 << 30,
		}
		if _, err := rpc.CreateVolume(ctx, r); status.Code(err) != codes.Unavailable {
			t.Fatalf("lost response: %v", err)
		}
		var pvc corev1.PersistentVolumeClaim
		if err := objects.objects.Get(ctx, client.ObjectKey{Namespace: discoveryNamespace, Name: "volume-" + r.Uid}, &pvc); err != nil {
			t.Fatal(err)
		}
		if foreign {
			pvc.Annotations = nil
			if err := objects.objects.Update(ctx, &pvc); err != nil {
				t.Fatal(err)
			}
			if _, err := rpc.CreateVolume(ctx, r); status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("foreign claim: %v", err)
			}
			continue
		}
		gotResponse, err := rpc.CreateVolume(ctx, r)
		got := gotResponse.GetVolume()
		if err != nil || got.GetKubernetes().GetClaimUid() != string(pvc.UID) {
			t.Fatalf("recovery: %v %v", got, err)
		}
		if err := objects.objects.Delete(ctx, &pvc); err != nil {
			t.Fatal(err)
		}
		gotResponse, err = rpc.CreateVolume(ctx, r)
		got = gotResponse.GetVolume()
		if err != nil || got.GetKubernetes().GetState() != pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_MISSING || got.GetKubernetes().GetClaimUid() != string(pvc.UID) {
			t.Fatalf("missing: %v %v", got, err)
		}
	}
}

func TestWatchVolumes(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscovery(t, objects.reading(claimServer{objects.objects}), runtimeconfig.Catalog{})
	ctx, cancel := context.WithTimeout(serviceContext(t, peertls.ActionsURI), 15*time.Second)
	defer cancel()
	create := func() *pb.Volume {
		t.Helper()
		volumeResponse, err := rpc.CreateVolume(ctx, &pb.CreateVolumeRequest{
			Uid:     uuid.NewString(),
			Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
			Layout:  volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
			PoolUid: createVolumePool(t, rpc, "ssd"), CapacityBytes: 1 << 30,
		})
		volume := volumeResponse.GetVolume()
		if err != nil {
			t.Fatal(err)
		}
		return volume
	}
	first := create()
	stream, err := rpc.WatchVolumes(ctx, &pb.WatchVolumesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	next := func() *pb.WatchVolumesResponse {
		t.Helper()
		frame, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		return frame
	}
	if rows := grpcstream.Opening(t, stream); len(rows) != 1 || rows[0].Uid != first.Uid {
		t.Fatalf("opening: %v", rows)
	}
	// Backing changes without a record write must reach the same stream.
	var pvc corev1.PersistentVolumeClaim
	if err := objects.objects.Get(ctx, client.ObjectKey{Namespace: discoveryNamespace, Name: first.GetKubernetes().GetClaimName()}, &pvc); err != nil {
		t.Fatal(err)
	}
	if err := objects.objects.Delete(ctx, &pvc); err != nil {
		t.Fatal(err)
	}
	if row := next().GetUpsert(); row.GetKubernetes().GetState() != pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_MISSING || row.Uid != first.Uid {
		t.Fatalf("claim removal: %v", row)
	}
	if _, err := rpc.DeleteVolume(ctx, &pb.DeleteVolumeRequest{Uid: first.Uid}); err != nil {
		t.Fatal(err)
	}
	for next().GetRemoved().GetUid() != first.Uid {
		// A deleting update may precede retirement.
	}
	second := create()
	for {
		row := next().GetUpsert()
		if row.GetUid() != second.Uid {
			t.Fatalf("unexpected update: %v", row)
		}
		if row.GetKubernetes().GetState() == pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_BOUND {
			break
		}
	}
}

func testPool(name string, ceiling *int64) *pb.CreateStoragePoolRequest {
	return &pb.CreateStoragePoolRequest{Name: name, IdempotencyKey: uuid.NewString(), Spec: &pb.StoragePoolSpec{
		Backend:      &pb.StoragePoolSpec_Kubernetes{Kubernetes: &pb.KubernetesStoragePool{StorageClass: "ssd-retain"}},
		CeilingBytes: ceiling,
	}}
}

func TestStoragePoolLastAllocation(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscovery(t, objects.reading(claimServer{objects.objects}), runtimeconfig.Catalog{})
	ctx := serviceContext(t, peertls.ActionsURI)
	const size int64 = 20 << 30
	create := testPool("builds", new(5*size))
	if _, err := rpc.CreateStoragePool(serviceContext(t, peertls.RuntimeProxyURI), create); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("launcher: %v", err)
	}
	resp, err := rpc.CreateStoragePool(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	uid := resp.Pool.Uid
	request := func(n int64) *pb.CreateVolumeRequest {
		return &pb.CreateVolumeRequest{
			Uid:     uuid.NewString(),
			PoolUid: uid,
			Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
			Layout:  volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE, CapacityBytes: n,
		}
	}
	usage := func(want int64) {
		t.Helper()
		list, err := rpc.ListStoragePools(ctx, &pb.ListStoragePoolsRequest{})
		if err != nil || len(list.Pools) != 1 || list.Pools[0].Uid != uid || list.Pools[0].RequestedBytes != want {
			t.Fatalf("want %d: %v %v", want, list, err)
		}
	}
	if _, err := rpc.CreateVolume(ctx, request(4*size)); err != nil {
		t.Fatal(err)
	}
	a, b := request(size), request(size)
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() { <-start; _, err := rpc.CreateVolume(ctx, a); results <- err }()
	close(start)
	_, other := rpc.CreateVolume(ctx, b)
	first := <-results
	if first != nil {
		first, other = other, first
		a, b = b, a
	}
	if first != nil || status.Code(other) != codes.ResourceExhausted {
		t.Fatalf("last allocation: %v, %v", first, other)
	}
	usage(5 * size)
	// The winning client lost the response. Its retry must not need free capacity.
	got, err := rpc.CreateVolume(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	v := got.Volume
	if v.Uid != a.Uid || v.Purpose != a.Purpose || v.Layout != a.Layout || v.CapacityBytes != a.CapacityBytes ||
		v.GetPoolUid() != uid || v.GetKubernetes().GetStorageClass() != "ssd-retain" || v.GetKubernetes().GetClaimUid() == "" || v.EnvironmentUid != "" {
		t.Fatal(v)
	}
	if _, err := rpc.GetVolume(ctx, &pb.GetVolumeRequest{Uid: b.Uid}); status.Code(err) != codes.NotFound {
		t.Fatalf("losing row: %v", err)
	}
	changed := request(size - 1)
	changed.Uid = a.Uid
	if _, err := rpc.CreateVolume(ctx, changed); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("changed intent: %v", err)
	}
	if _, err := rpc.DeleteStoragePool(ctx, &pb.DeleteStoragePoolRequest{Uid: uid}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("in use: %v", err)
	}
	if _, err := rpc.UpdateStoragePool(ctx, &pb.UpdateStoragePoolRequest{Uid: uid, Spec: testPool("builds", new(size)).Spec}); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("shrink: %v", err)
	}
	// The PVC protection finalizer blocks retirement. A retained PV does not.
	var pvc corev1.PersistentVolumeClaim
	if err := objects.objects.Get(ctx, client.ObjectKey{Namespace: discoveryNamespace, Name: v.GetKubernetes().GetClaimName()}, &pvc); err != nil {
		t.Fatal(err)
	}
	pv := &corev1.PersistentVolume{}
	pv.Name = "retained"
	pv.Spec.PersistentVolumeReclaimPolicy = corev1.PersistentVolumeReclaimRetain
	pv.Spec.ClaimRef = &corev1.ObjectReference{Name: pvc.Name, Namespace: pvc.Namespace, UID: pvc.UID}
	if err := objects.objects.Create(ctx, pv); err != nil {
		t.Fatal(err)
	}
	pvc.Finalizers = []string{"kubernetes.io/pvc-protection"}
	if err := objects.objects.Update(ctx, &pvc); err != nil {
		t.Fatal(err)
	}
	del := &pb.DeleteVolumeRequest{Uid: a.Uid}
	if _, err := rpc.DeleteVolume(ctx, del); status.Code(err) != codes.Unavailable {
		t.Fatalf("pending deletion: %v", err)
	}
	usage(5 * size)
	if err := objects.objects.Get(ctx, client.ObjectKeyFromObject(&pvc), &pvc); err != nil {
		t.Fatal(err)
	}
	pvc.Finalizers = nil
	if err := objects.objects.Update(ctx, &pvc); err != nil {
		t.Fatal(err)
	}
	usage(5 * size)
	for range 2 {
		if _, err := rpc.DeleteVolume(ctx, del); err != nil {
			t.Fatal(err)
		}
		usage(4 * size)
	}
	if err := objects.objects.Get(ctx, client.ObjectKeyFromObject(pv), pv); err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.CreateVolume(ctx, b); err != nil {
		t.Fatal(err)
	}
	usage(5 * size)
}

func TestStoragePoolPendingAndRecovery(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscovery(t, objects.reading(lostReply{claimServer{objects.objects}}), runtimeconfig.Catalog{})
	ctx := serviceContext(t, peertls.ActionsURI)
	req := testPool("builds", new(int64(20<<30)))
	got, err := rpc.CreateStoragePool(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	uid := got.Pool.Uid
	r := &pb.CreateVolumeRequest{
		Uid:     uuid.NewString(),
		PoolUid: uid,
		Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		Layout:  volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE, CapacityBytes: 20 << 30,
	}
	if _, err := rpc.CreateVolume(ctx, r); status.Code(err) != codes.Unavailable {
		t.Fatalf("lost reply: %v", err)
	}
	check := func() {
		t.Helper()
		resp, err := rpc.GetStoragePool(ctx, &pb.GetStoragePoolRequest{Name: req.Name, CreateIdempotencyKey: req.IdempotencyKey})
		if err != nil || resp.Pool.RequestedBytes != r.CapacityBytes {
			t.Fatalf("usage: %v %v", resp, err)
		}
	}
	check()
	if _, err := rpc.CreateVolume(ctx, r); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestStoragePoolIncarnation(t *testing.T) {
	rpc := serveDiscovery(t, baseReader(t), runtimeconfig.Catalog{})
	ctx := serviceContext(t, peertls.ActionsURI)
	create := testPool("archive", nil)
	a, err := rpc.CreateStoragePool(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	spec := testPool("archive", new(int64(0))).Spec
	update := &pb.UpdateStoragePoolRequest{Uid: a.Pool.Uid, Spec: spec}
	if _, err := rpc.UpdateStoragePool(ctx, update); err != nil {
		t.Fatal(err)
	}
	retry, err := rpc.CreateStoragePool(ctx, create)
	if err != nil || retry.Pool.Uid != a.Pool.Uid || retry.Pool.Spec.CeilingBytes == nil {
		t.Fatalf("replay changed ceiling: %v %v", retry, err)
	}
	spec.GetKubernetes().StorageClass = "other"
	if _, err := rpc.UpdateStoragePool(ctx, update); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("mutable placement: %v", err)
	}
	del := &pb.DeleteStoragePoolRequest{Uid: a.Pool.Uid}
	if _, err := rpc.DeleteStoragePool(ctx, del); err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.CreateStoragePool(ctx, create); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("resurrected key: %v", err)
	}
	b, err := rpc.CreateStoragePool(ctx, testPool("archive", nil))
	if err != nil || b.Pool.Uid == a.Pool.Uid {
		t.Fatalf("replacement: %v %v", b, err)
	}
	if _, err := rpc.DeleteStoragePool(ctx, del); err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.GetStoragePool(ctx, &pb.GetStoragePoolRequest{Name: create.Name, CreateIdempotencyKey: create.IdempotencyKey}); status.Code(err) != codes.NotFound {
		t.Fatalf("adopted replacement: %v", err)
	}
	if _, err := rpc.GetStoragePool(ctx, &pb.GetStoragePoolRequest{Name: create.Name}); err != nil {
		t.Fatal(err)
	}
}

func TestUnpooledVolumeKeepsItsUID(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscovery(t, objects.reading(claimServer{objects.objects}), runtimeconfig.Catalog{})
	ctx := serviceContext(t, peertls.ActionsURI)
	const class = "ssd-retain"
	legacy := &pb.CreateVolumeRequest{
		Uid:     uuid.NewString(),
		Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		Layout:  volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE, CapacityBytes: 20 << 30,
	}
	if _, err := rpc.CreateVolume(ctx, legacy); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing pool: %v", err)
	}
	// Simulate a Volume created before the pool API was available.
	v, err := objects.rows.CreateVolume(ctx, recordstore.Volume{
		UID: uuid.MustParse(legacy.Uid), Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		Layout:     templatespec.VolumeLayout{Type: templatespec.DirectoryTree},
		Kubernetes: recordstore.KubernetesVolume{StorageClass: class}, CapacityBytes: legacy.CapacityBytes,
	})
	if err != nil {
		t.Fatal(err)
	}
	pin, err := volumebacking.Provision(ctx, objects.rows, objects.objects, claimServer{objects.objects}, discoveryNamespace, v)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := rpc.CreateStoragePool(ctx, testPool("builds", nil))
	if err != nil {
		t.Fatal(err)
	}
	legacy.PoolUid = pool.Pool.Uid
	rejectReplay := func() {
		t.Helper()
		if _, err := rpc.CreateVolume(ctx, legacy); status.Code(err) != codes.AlreadyExists {
			t.Fatalf("pool request adopted legacy UID: %v", err)
		}
	}
	rejectReplay()
	got, err := rpc.GetVolume(ctx, &pb.GetVolumeRequest{Uid: legacy.Uid})
	if err != nil {
		t.Fatal(err)
	}
	if vol := got.Volume; vol.PoolUid != nil || vol.Uid != legacy.Uid || vol.Purpose != legacy.Purpose ||
		vol.Layout != legacy.Layout || vol.CapacityBytes != legacy.CapacityBytes ||
		vol.GetKubernetes().GetStorageClass() != class || vol.GetKubernetes().GetClaimUid() != pin.UID || vol.GetKubernetes().GetState() != pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_BOUND {
		t.Fatalf("legacy inventory changed: %v", vol)
	}
	usage, err := rpc.GetStoragePool(ctx, &pb.GetStoragePoolRequest{Name: "builds"})
	if err != nil || usage.Pool.RequestedBytes != 0 {
		t.Fatalf("unpooled Volume charged: %v %v", usage, err)
	}
	if _, err := rpc.DeleteVolume(ctx, &pb.DeleteVolumeRequest{Uid: legacy.Uid}); err != nil {
		t.Fatal(err)
	}
	rejectReplay()
	if _, err := rpc.GetVolume(ctx, &pb.GetVolumeRequest{Uid: legacy.Uid}); status.Code(err) != codes.NotFound {
		t.Fatalf("retired Volume: %v", err)
	}
}
