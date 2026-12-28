package service

import (
	"context"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/volumebacking"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

func TestIndependentVolumeClasses(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscovery(t, objects.reading(claimServer{objects.objects}), runtimeconfig.Catalog{})
	ctx := serviceContext(t, peertls.ActionsURI)
	launcher := serviceContext(t, peertls.RuntimeProxyURI)
	for _, tt := range []struct {
		purpose, layout, class string
		mode                   corev1.PersistentVolumeMode
		size                   int64
	}{
		{"Workspace", "BlockFilesystem", "piraeus-hdd-local", corev1.PersistentVolumeBlock, 100 << 30},
		{"HarnessStore", "RawDiskImage", "piraeus-ssd-local", corev1.PersistentVolumeFilesystem, 10 << 30},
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
		var pvc corev1.PersistentVolumeClaim
		if err := objects.objects.Get(ctx, client.ObjectKey{Namespace: discoveryNamespace, Name: got.ClaimName}, &pvc); err != nil {
			t.Fatal(err)
		}
		if *pvc.Spec.StorageClassName != tt.class || *pvc.Spec.VolumeMode != tt.mode || pvc.Spec.Resources.Requests.Storage().Value() != tt.size || got.ClaimUid != string(pvc.UID) {
			t.Fatal(pvc.Spec)
		}
		retryResponse, err := rpc.CreateVolume(ctx, r)
		retry := retryResponse.GetVolume()
		if err != nil || retry.ClaimUid != got.ClaimUid {
			t.Fatalf("retry %v %v", retry, err)
		}
		del := &pb.DeleteVolumeRequest{Uid: r.Uid}
		if _, err := rpc.DeleteVolume(launcher, del); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("launcher delete: %v", err)
		}
		if tt.purpose == "Workspace" {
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
	if err != nil || len(list.Volumes) != 1 || list.Volumes[0].BackingState != "Replaced" {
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
	r := &pb.CreateVolumeRequest{Uid: uuid.NewString(), Purpose: "Workspace", Layout: "DirectoryTree", PoolUid: createVolumePool(t, rpc, "ssd"), CapacityBytes: 1 << 30}
	volumeResponse, err := rpc.CreateVolume(ctx, r)
	volume := volumeResponse.GetVolume()
	if err != nil {
		t.Fatal(err)
	}
	var pvc corev1.PersistentVolumeClaim
	if err := objects.objects.Get(ctx, client.ObjectKey{Namespace: discoveryNamespace, Name: volume.ClaimName}, &pvc); err != nil {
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
		r := &pb.CreateVolumeRequest{Uid: uuid.NewString(), Purpose: "HarnessStore", Layout: "DirectoryTree", PoolUid: createVolumePool(t, rpc, "ssd"), CapacityBytes: 1 << 30}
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
		if err != nil || got.ClaimUid != string(pvc.UID) {
			t.Fatalf("recovery: %v %v", got, err)
		}
		if err := objects.objects.Delete(ctx, &pvc); err != nil {
			t.Fatal(err)
		}
		gotResponse, err = rpc.CreateVolume(ctx, r)
		got = gotResponse.GetVolume()
		if err != nil || got.BackingState != "Missing" || got.ClaimUid != string(pvc.UID) {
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
		volumeResponse, err := rpc.CreateVolume(ctx, &pb.CreateVolumeRequest{Uid: uuid.NewString(), Purpose: "Workspace", Layout: "DirectoryTree", PoolUid: createVolumePool(t, rpc, "ssd"), CapacityBytes: 1 << 30})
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
	if rows := grpcstream.Opening(t, stream); len(rows) != 1 || rows[0].Request.Uid != first.Request.Uid {
		t.Fatalf("opening: %v", rows)
	}
	// Backing changes without a record write must reach the same stream.
	var pvc corev1.PersistentVolumeClaim
	if err := objects.objects.Get(ctx, client.ObjectKey{Namespace: discoveryNamespace, Name: first.ClaimName}, &pvc); err != nil {
		t.Fatal(err)
	}
	if err := objects.objects.Delete(ctx, &pvc); err != nil {
		t.Fatal(err)
	}
	if row := next().GetUpsert(); row.GetBackingState() != "Missing" || row.Request.Uid != first.Request.Uid {
		t.Fatalf("claim removal: %v", row)
	}
	if _, err := rpc.DeleteVolume(ctx, &pb.DeleteVolumeRequest{Uid: first.Request.Uid}); err != nil {
		t.Fatal(err)
	}
	for next().GetRemoved().GetUid() != first.Request.Uid {
		// A deleting update may precede retirement.
	}
	second := create()
	for {
		row := next().GetUpsert()
		if row.GetRequest().GetUid() != second.Request.Uid {
			t.Fatalf("unexpected update: %v", row)
		}
		if row.BackingState == "Bound" {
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
		return &pb.CreateVolumeRequest{Uid: uuid.NewString(), PoolUid: uid, Purpose: "Workspace", Layout: "DirectoryTree", CapacityBytes: n}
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
	if v.GetPoolUid() != uid || v.GetKubernetes().GetStorageClass() != "ssd-retain" || v.GetKubernetes().GetClaimUid() != v.ClaimUid || v.EnvironmentUid != "" {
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
	if err := objects.objects.Get(ctx, client.ObjectKey{Namespace: discoveryNamespace, Name: v.ClaimName}, &pvc); err != nil {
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
	r := &pb.CreateVolumeRequest{Uid: uuid.NewString(), PoolUid: uid, Purpose: "Workspace", Layout: "DirectoryTree", CapacityBytes: 20 << 30}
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

func TestAssignLegacyVolumePool(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscovery(t, objects.reading(claimServer{objects.objects}), runtimeconfig.Catalog{})
	ctx := serviceContext(t, peertls.ActionsURI)
	const class = "ssd-retain"
	legacy := &pb.CreateVolumeRequest{Uid: uuid.NewString(), Purpose: "Workspace", Layout: "DirectoryTree", CapacityBytes: 20 << 30}
	if _, err := rpc.CreateVolume(ctx, legacy); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("missing pool: %v", err)
	}
	// Simulate a Volume created before the pool API was available.
	v, err := objects.rows.CreateVolume(ctx, recordstore.Volume{
		UID: uuid.MustParse(legacy.Uid), Purpose: recordstore.Workspace,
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
	makePool := func(name, class string, ceiling *int64) string {
		t.Helper()
		req := testPool(name, ceiling)
		req.Spec.GetKubernetes().StorageClass = class
		p, err := rpc.CreateStoragePool(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return p.Pool.Uid
	}
	assign := func(uid string, want codes.Code) {
		t.Helper()
		response, err := rpc.AssignVolumePool(ctx, &pb.AssignVolumePoolRequest{VolumeUid: legacy.Uid, PoolUid: uid})
		if status.Code(err) != want {
			t.Fatalf("assignment: got %v, want %v", err, want)
		}
		if err == nil && (response.Volume.ClaimUid != pin.UID || response.Volume.GetPoolUid() != uid) {
			t.Fatalf("unexpected migration: %v", response)
		}
	}
	assign(makePool("wrong", "hdd", nil), codes.FailedPrecondition)
	assign(makePool("full", class, new(int64(0))), codes.ResourceExhausted)
	uid := makePool("operator", class, nil)
	assign(uid, codes.OK)
	assign(uid, codes.OK)
	assign(makePool("same-class", class, nil), codes.FailedPrecondition)
	legacy.PoolUid = uid
	if _, err := rpc.CreateVolume(ctx, legacy); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("pool request adopted legacy UID: %v", err)
	}
	usage, err := rpc.GetStoragePool(ctx, &pb.GetStoragePoolRequest{Name: "operator"})
	if err != nil || usage.Pool.RequestedBytes != legacy.CapacityBytes {
		t.Fatalf("charge: %v %v", usage, err)
	}
}
