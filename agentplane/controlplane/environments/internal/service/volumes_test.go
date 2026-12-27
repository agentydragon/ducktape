package service

import (
	"context"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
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
		r := &pb.CreateVolumeRequest{Uid: uuid.NewString(), Purpose: tt.purpose, Layout: tt.layout, StorageClass: tt.class, CapacityBytes: tt.size}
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
	r := &pb.CreateVolumeRequest{Uid: uuid.NewString(), Purpose: "Workspace", Layout: "DirectoryTree", StorageClass: "ssd", CapacityBytes: 1 << 30}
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
		r := &pb.CreateVolumeRequest{Uid: uuid.NewString(), Purpose: "HarnessStore", Layout: "DirectoryTree", StorageClass: "ssd", CapacityBytes: 1 << 30}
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
		volumeResponse, err := rpc.CreateVolume(ctx, &pb.CreateVolumeRequest{Uid: uuid.NewString(), Purpose: "Workspace", Layout: "DirectoryTree", StorageClass: "ssd", CapacityBytes: 1 << 30})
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
