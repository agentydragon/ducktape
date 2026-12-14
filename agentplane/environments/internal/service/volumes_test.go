package service

import (
	"context"
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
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
		got, err := rpc.CreateVolume(ctx, r)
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
		retry, err := rpc.CreateVolume(ctx, r)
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
