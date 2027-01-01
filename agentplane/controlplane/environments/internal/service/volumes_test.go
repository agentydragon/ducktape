package service

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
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

// serveVolumes serves Environments over a policy holding one Identity, whose UID it returns to own the test's Volumes.
func serveVolumes(t *testing.T, objects testObjects) (pb.EnvironmentServiceClient, string) {
	t.Helper()
	policy := newPolicy(t)
	rpc, _ := serveDiscoveryWithOptions(t, policy, objects, runtimeconfig.Catalog{}, nil, nil)
	return rpc, policy.CreateIdentityAndWait(t, "test-volume-owner").UID
}

func TestVolumeManagerOnlyHasUnaryVolumeAccess(t *testing.T) {
	objects := baseReader(t)
	const manager = peertls.AppURI
	policy := newPolicy(t)
	owner := policy.CreateIdentityAndWait(t, "test-volume-owner").UID
	s := newService(t, policy, objects.reading(claimServer{objects.objects}), runtimeconfig.Catalog{}, Options{
		Claims: environmentclaims.Disabled(),
	})
	methods, err := (DirectServiceMethods{
		manager: {pb.EnvironmentService_CreateStoragePool_FullMethodName, pb.EnvironmentService_WatchVolumes_FullMethodName},
		peertls.GitHubObserverURI: {
			pb.EnvironmentService_CreateVolume_FullMethodName,
			pb.EnvironmentService_GetVolume_FullMethodName,
			pb.EnvironmentService_ListVolumes_FullMethodName,
			pb.EnvironmentService_DeleteVolume_FullMethodName,
		},
	}).Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	rpc := pb.NewEnvironmentServiceClient(serveFixture(t, methods, func(server *grpc.Server) { pb.RegisterEnvironmentServiceServer(server, s) }))
	pool, err := rpc.CreateStoragePool(serviceContext(t, manager), testPool("test-pool", nil))
	if err != nil {
		t.Fatal(err)
	}
	ctx := serviceContext(t, peertls.GitHubObserverURI)
	r := &pb.CreateVolumeRequest{
		Uid:         uuid.NewString(),
		IdentityUid: owner,
		Purpose:     volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		Layout:      volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
		PoolUid:     pool.Pool.Uid, CapacityBytes: 1<<30 + 1,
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
	_, err = rpc.CreateEnvironment(ctx, &pb.CreateEnvironmentRequest{Name: "blocked", Spec: recordstoretesting.PodSpec(r.Uid, uuid.NewString())})
	denied("attach volume", err)
	_, err = rpc.DeleteEnvironment(ctx, &pb.DeleteEnvironmentRequest{EnvironmentUid: uuid.NewString()})
	denied("delete environment", err)
	if _, err := rpc.DeleteVolume(ctx, &pb.DeleteVolumeRequest{Uid: r.Uid}); err != nil {
		t.Fatal(err)
	}
}

func TestCreateVolumeRejectsUnspecifiedAndUnknownEnums(t *testing.T) {
	objects := baseReader(t)
	rpc, owner := serveVolumes(t, objects.reading(claimServer{objects.objects}))
	ctx := serviceContext(t, peertls.ActionsURI)
	pool := createVolumePool(t, rpc, "ssd")
	for _, value := range []int32{0, 99} {
		r := &pb.CreateVolumeRequest{
			Uid: uuid.NewString(), IdentityUid: owner, PoolUid: pool, CapacityBytes: 1 << 30,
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

func TestIndependentVolumeClasses(t *testing.T) {
	objects := baseReader(t)
	rpc, owner := serveVolumes(t, objects.reading(claimServer{objects.objects}))
	ctx := serviceContext(t, peertls.ActionsURI)
	ungranted := serviceContext(t, peertls.RuntimeProxyURI)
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
		r := &pb.CreateVolumeRequest{Uid: uuid.NewString(), IdentityUid: owner, Purpose: tt.purpose, Layout: tt.layout, PoolUid: createVolumePool(t, rpc, tt.class), CapacityBytes: tt.size}
		if _, err := rpc.CreateVolume(ungranted, r); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("ungranted create: %v", err)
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
		if _, err := rpc.DeleteVolume(ungranted, del); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("ungranted delete: %v", err)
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
	rpc, owner := serveVolumes(t, objects.reading(protectedClaimServer{claimServer{objects.objects}}))
	ctx := serviceContext(t, peertls.ActionsURI)
	r := &pb.CreateVolumeRequest{
		Uid:         uuid.NewString(),
		IdentityUid: owner,
		Purpose:     volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		Layout:      volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
		PoolUid:     createVolumePool(t, rpc, "ssd"), CapacityBytes: 1 << 30,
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
	rpc, owner := serveVolumes(t, objects.reading(lostReply{claimServer{objects.objects}}))
	ctx := serviceContext(t, peertls.ActionsURI)
	for _, foreign := range []bool{false, true} {
		r := &pb.CreateVolumeRequest{
			Uid:         uuid.NewString(),
			IdentityUid: owner,
			Purpose:     volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE,
			Layout:      volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
			PoolUid:     createVolumePool(t, rpc, "ssd"), CapacityBytes: 1 << 30,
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
	rpc, owner := serveVolumes(t, objects.reading(claimServer{objects.objects}))
	ctx, cancel := context.WithTimeout(serviceContext(t, peertls.ActionsURI), 15*time.Second)
	defer cancel()
	create := func() *pb.Volume {
		t.Helper()
		volumeResponse, err := rpc.CreateVolume(ctx, &pb.CreateVolumeRequest{
			Uid:         uuid.NewString(),
			IdentityUid: owner,
			Purpose:     volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
			Layout:      volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
			PoolUid:     createVolumePool(t, rpc, "ssd"), CapacityBytes: 1 << 30,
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

type pausedVolumePageClaim struct {
	client.WithWatch
	name    string
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (c *pausedVolumePageClaim) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*corev1.PersistentVolumeClaim); ok && key.Name == c.name {
		c.once.Do(func() { c.entered <- struct{}{} })
		select {
		case <-c.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return c.WithWatch.Get(ctx, key, obj, opts...)
}

func TestVolumePagesAcrossConcurrentAttachmentAndDeletion(t *testing.T) {
	objects := baseReader(t)
	policy := newPolicy(t)
	writer, _ := serveDiscoveryWithOptions(t, policy, objects.reading(claimServer{objects.objects}), runtimeconfig.Catalog{}, nil, nil)
	owner := policy.CreateIdentityAndWait(t, "test-volume-page-owner")
	ctx, cancel := context.WithTimeout(serviceContext(t, peertls.ActionsURI), 30*time.Second)
	defer cancel()
	pool := createVolumePool(t, writer, "test-volume-page-class")

	uid := func(index byte) string {
		return (uuid.UUID{6: 0x40, 8: 0x80, 15: index}).String()
	}
	create := func(index byte, purpose volumepb.VolumePurpose) *pb.Volume {
		t.Helper()
		resp, err := writer.CreateVolume(ctx, &pb.CreateVolumeRequest{
			Uid: uid(index), IdentityUid: owner.UID, PoolUid: pool, Purpose: purpose,
			Layout: volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE, CapacityBytes: 1 << 30,
		})
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetVolume()
	}
	var firstPage []*pb.Volume
	for index := byte(1); index <= 32; index++ {
		firstPage = append(firstPage, create(index, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE))
	}
	workspace := create(33, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE)
	harness := create(34, volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE)
	deleting := create(35, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE)
	retired := create(36, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE)
	pause := &pausedVolumePageClaim{
		WithWatch: objects.objects, name: firstPage[0].GetKubernetes().GetClaimName(),
		entered: make(chan struct{}, 1), release: make(chan struct{}),
	}
	reader, _ := serveDiscoveryWithOptions(t, policy, objects.reading(pause), runtimeconfig.Catalog{}, nil, nil)
	type pageResult struct {
		page *pb.ListVolumesResponse
		err  error
	}
	result := make(chan pageResult, 1)
	go func() {
		page, err := reader.ListVolumes(ctx, &pb.ListVolumesRequest{})
		result <- pageResult{page, err}
	}()
	channeltest.Receive(t, ctx, pause.entered, "first page reaches its first PVC")
	// Commit changes above the cursor while the first page is still projecting backing state.
	env, err := writer.CreateEnvironment(ctx, &pb.CreateEnvironmentRequest{
		Name: "test-volume-page-environment", ActingIdentityUid: owner.UID,
		Spec: recordstoretesting.PodSpec(workspace.GetUid(), harness.GetUid()),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := objects.rows.BeginVolumeDeletion(ctx, uuid.MustParse(deleting.GetUid()), false); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.DeleteVolume(ctx, &pb.DeleteVolumeRequest{Uid: retired.GetUid()}); err != nil {
		t.Fatal(err)
	}
	inserted := create(37, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE)
	close(pause.release)

	first := channeltest.Receive(t, ctx, result, "first Volume page")
	checkPage := func(got, want *pb.ListVolumesResponse, err error) {
		t.Helper()
		if err != nil || !proto.Equal(got, want) {
			t.Fatalf("Volume page = %v, %v; want %v", got, err, want)
		}
	}
	checkPage(first.page, &pb.ListVolumesResponse{Volumes: firstPage, NextAfterUid: uid(32)}, first.err)

	for _, volume := range []*pb.Volume{workspace, harness} {
		volume.EnvironmentUid = env.GetUid()
	}
	deleting.Deleting = true
	lastPage := []*pb.Volume{workspace, harness, deleting, inserted}
	next, err := reader.ListVolumes(ctx, &pb.ListVolumesRequest{AfterUid: first.page.GetNextAfterUid()})
	checkPage(next, &pb.ListVolumesResponse{Volumes: lastPage}, err)

	stream, err := reader.WatchVolumes(ctx, &pb.WatchVolumesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	all := slices.Concat(firstPage, lastPage)
	if got := grpcstream.Opening(t, stream); !slices.EqualFunc(got, all, func(a, b *pb.Volume) bool { return proto.Equal(a, b) }) {
		t.Fatalf("opening Volume watch = %v; want %v", got, all)
	}

	// A retirement after the page query affects the live PVC observation, not the page membership.
	snapshotPause := &pausedVolumePageClaim{
		WithWatch: objects.objects, name: firstPage[0].GetKubernetes().GetClaimName(),
		entered: make(chan struct{}, 1), release: make(chan struct{}),
	}
	snapshotReader, _ := serveDiscoveryWithOptions(t, policy, objects.reading(snapshotPause), runtimeconfig.Catalog{}, nil, nil)
	go func() {
		page, err := snapshotReader.ListVolumes(ctx, &pb.ListVolumesRequest{})
		result <- pageResult{page, err}
	}()
	channeltest.Receive(t, ctx, snapshotPause.entered, "snapshot page reaches its first PVC")
	if _, err := writer.DeleteVolume(ctx, &pb.DeleteVolumeRequest{Uid: uid(2)}); err != nil {
		t.Fatal(err)
	}
	close(snapshotPause.release)
	snapshot := channeltest.Receive(t, ctx, result, "snapshot Volume page")
	storedThenRetired := proto.CloneOf(firstPage[1])
	storedThenRetired.GetKubernetes().State = pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_MISSING
	firstPage[1] = storedThenRetired
	checkPage(snapshot.page, &pb.ListVolumesResponse{Volumes: firstPage, NextAfterUid: uid(32)}, snapshot.err)
}

func testPool(name string, ceiling *int64) *pb.CreateStoragePoolRequest {
	return &pb.CreateStoragePoolRequest{Name: name, IdempotencyKey: uuid.NewString(), Spec: &pb.StoragePoolSpec{
		Backend:      &pb.StoragePoolSpec_Kubernetes{Kubernetes: &pb.KubernetesStoragePool{StorageClass: "ssd-retain"}},
		CeilingBytes: ceiling,
	}}
}

func TestStoragePoolLastAllocation(t *testing.T) {
	objects := baseReader(t)
	rpc, owner := serveVolumes(t, objects.reading(claimServer{objects.objects}))
	ctx := serviceContext(t, peertls.ActionsURI)
	const size int64 = 20 << 30
	create := testPool("builds", new(5*size))
	if _, err := rpc.CreateStoragePool(serviceContext(t, peertls.RuntimeProxyURI), create); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted: %v", err)
	}
	resp, err := rpc.CreateStoragePool(ctx, create)
	if err != nil {
		t.Fatal(err)
	}
	uid := resp.Pool.Uid
	request := func(n int64) *pb.CreateVolumeRequest {
		return &pb.CreateVolumeRequest{
			Uid:         uuid.NewString(),
			IdentityUid: owner,
			PoolUid:     uid,
			Purpose:     volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
			Layout:      volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE, CapacityBytes: n,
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
	rpc, owner := serveVolumes(t, objects.reading(lostReply{claimServer{objects.objects}}))
	ctx := serviceContext(t, peertls.ActionsURI)
	req := testPool("builds", new(int64(20<<30)))
	got, err := rpc.CreateStoragePool(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	uid := got.Pool.Uid
	r := &pb.CreateVolumeRequest{
		Uid:         uuid.NewString(),
		IdentityUid: owner,
		PoolUid:     uid,
		Purpose:     volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		Layout:      volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE, CapacityBytes: 20 << 30,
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

func TestCreateVolumeRequiresExistingPool(t *testing.T) {
	objects := baseReader(t)
	rpc, owner := serveVolumes(t, objects.reading(claimServer{objects.objects}))
	ctx := serviceContext(t, peertls.ActionsURI)
	r := &pb.CreateVolumeRequest{
		Uid: uuid.NewString(), IdentityUid: owner, Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		Layout: volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE, CapacityBytes: 1 << 30,
	}
	if _, err := rpc.CreateVolume(ctx, r); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing pool: %v", err)
	}
	r.PoolUid = uuid.NewString()
	if _, err := rpc.CreateVolume(ctx, r); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown pool: %v", err)
	}
	if _, err := rpc.GetVolume(ctx, &pb.GetVolumeRequest{Uid: r.Uid}); status.Code(err) != codes.NotFound {
		t.Fatalf("rejected request left a Volume: %v", err)
	}
}

func TestVolumesAttachOnlyToEnvironmentsOfTheirIdentity(t *testing.T) {
	policy := newPolicy(t)
	objects := baseReader(t)
	rpc, _ := serveDiscoveryWithOptions(t, policy, objects.reading(claimServer{objects.objects}), runtimeconfig.Catalog{}, nil, nil)
	owner := policy.CreateIdentityAndWait(t, "test-volume-owner")
	other := policy.CreateIdentityAndWait(t, "test-other-identity")
	ctx := serviceContext(t, peertls.ActionsURI)
	pool := createVolumePool(t, rpc, "fast")
	if _, err := rpc.CreateVolume(ctx, &pb.CreateVolumeRequest{
		Uid: uuid.NewString(), PoolUid: pool, Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		Layout: volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE, CapacityBytes: 1 << 30,
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("Volume of no Identity: %v", err)
	}
	create := func(purpose volumepb.VolumePurpose) string {
		t.Helper()
		created, err := rpc.CreateVolume(ctx, &pb.CreateVolumeRequest{
			Uid: uuid.NewString(), IdentityUid: owner.UID, PoolUid: pool, Purpose: purpose,
			Layout: volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE, CapacityBytes: 1 << 30,
		})
		if err != nil {
			t.Fatal(err)
		}
		if created.GetVolume().GetIdentityUid() != owner.UID {
			t.Fatalf("created Volume has Identity %q, want %q", created.GetVolume().GetIdentityUid(), owner.UID)
		}
		return created.GetVolume().GetUid()
	}
	spec := recordstoretesting.PodSpec(create(volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE), create(volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE))
	if _, err := rpc.CreateEnvironment(ctx, &pb.CreateEnvironmentRequest{Name: "test-other-identity-environment", ActingIdentityUid: other.UID, Spec: spec}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("attach as another Identity: %v", err)
	}
	if _, err := rpc.CreateEnvironment(ctx, &pb.CreateEnvironmentRequest{Name: "test-owner-environment", ActingIdentityUid: owner.UID, Spec: spec}); err != nil {
		t.Fatalf("attach as the Volumes' Identity: %v", err)
	}
}
