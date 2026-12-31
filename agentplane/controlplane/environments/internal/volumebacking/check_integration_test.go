package volumebacking

import (
	"context"
	"errors"
	"os"
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestMain(m *testing.M) { os.Exit(recordstoretesting.RunTests(m.Run)) }

type unavailable struct{ client.Reader }

func (unavailable) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return context.DeadlineExceeded
}

func TestCheckPinnedVolume(t *testing.T) {
	ctx := t.Context()
	s, _ := recordstoretesting.Listening(t)
	v, err := s.CreateVolume(ctx, recordstore.Volume{UID: uuid.New(), PoolUID: recordstoretesting.Pool(t, s, "piraeus-ssd-local"), IdentityUID: uuid.New(), CapacityBytes: 10 << 30, Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, Layout: environmentapi.VolumeLayout{Type: environmentapi.DirectoryTree}})
	if err != nil {
		t.Fatal(err)
	}
	k := fake.NewClientBuilder().Build()
	c := Checker{Volumes: s, APIReader: k}
	check := func(want pb.KubernetesVolumeState) {
		t.Helper()
		if got, err := c.Check(ctx, v.UID); err != nil || got != want {
			t.Fatalf("check = %s, %v; want %s", got, err, want)
		}
	}
	check(pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_PROVISIONING)
	pin := recordstore.ClaimPin{Namespace: "dev", Name: "state", UID: "original"}
	if err := s.PinClaim(ctx, v.UID, pin); err != nil {
		t.Fatal(err)
	}
	check(pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_MISSING)
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "dev", Name: "state", UID: "original", Finalizers: []string{"example.com/hold"}}}
	if err := k.Create(ctx, pvc); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		phase corev1.PersistentVolumeClaimPhase
		want  pb.KubernetesVolumeState
	}{
		{corev1.ClaimPending, pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_PENDING},
		{corev1.ClaimLost, pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_LOST},
		{corev1.ClaimBound, pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_BOUND},
	} {
		pvc.Status.Phase = tt.phase
		if err := k.Status().Update(ctx, pvc); err != nil {
			t.Fatal(err)
		}
		check(tt.want)
	}
	other := c
	other.APIReader = unavailable{}
	if got, err := other.Check(ctx, v.UID); got != pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_UNKNOWN || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %s %v", got, err)
	}
	if err := k.Delete(ctx, pvc); err != nil {
		t.Fatal(err)
	}
	check(pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_TERMINATING)
	if err := k.Get(ctx, client.ObjectKeyFromObject(pvc), pvc); err != nil {
		t.Fatal(err)
	}
	pvc.Finalizers = nil
	if err := k.Update(ctx, pvc); err != nil {
		t.Fatal(err)
	}
	check(pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_MISSING)
	replacement := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "dev", Name: "state", UID: "new"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
	if err := k.Create(ctx, replacement); err != nil {
		t.Fatal(err)
	}
	check(pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_REPLACED)
	_, got, err := s.Volume(ctx, v.UID)
	if err != nil || got == nil || *got != pin {
		t.Fatalf("original pin: %+v, %v", got, err)
	}
}
