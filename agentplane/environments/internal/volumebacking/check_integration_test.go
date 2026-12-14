package volumebacking

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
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
	v := recordstore.Volume{UID: uuid.New(), Purpose: recordstore.HarnessStore, Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}}
	if err := s.CreateVolume(ctx, v); err != nil {
		t.Fatal(err)
	}
	k := fake.NewClientBuilder().Build()
	c := Checker{Volumes: s, ClusterID: "a", APIReader: k}
	check := func(want State) {
		t.Helper()
		if got, err := c.Check(ctx, v.UID); err != nil || got != want {
			t.Fatalf("check = %s, %v; want %s", got, err, want)
		}
	}
	check(Provisioning)
	pin := recordstore.ClaimPin{ClusterID: "a", Namespace: "dev", Name: "state", UID: "original"}
	if err := s.PinClaim(ctx, v.UID, pin); err != nil {
		t.Fatal(err)
	}
	check(Missing)
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "dev", Name: "state", UID: "original", Finalizers: []string{"example.com/hold"}}}
	if err := k.Create(ctx, pvc); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		phase corev1.PersistentVolumeClaimPhase
		want  State
	}{{corev1.ClaimPending, Pending}, {corev1.ClaimLost, Lost}, {corev1.ClaimBound, Bound}} {
		pvc.Status.Phase = tt.phase
		if err := k.Status().Update(ctx, pvc); err != nil {
			t.Fatal(err)
		}
		check(tt.want)
	}
	other := c
	other.ClusterID = "b"
	if got, err := other.Check(ctx, v.UID); got != Unknown || err == nil {
		t.Fatalf("wrong cluster: %s %v", got, err)
	}
	other = c
	other.APIReader = unavailable{}
	if got, err := other.Check(ctx, v.UID); got != Unknown || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %s %v", got, err)
	}
	if err := k.Delete(ctx, pvc); err != nil {
		t.Fatal(err)
	}
	check(Terminating)
	if err := k.Get(ctx, client.ObjectKeyFromObject(pvc), pvc); err != nil {
		t.Fatal(err)
	}
	pvc.Finalizers = nil
	if err := k.Update(ctx, pvc); err != nil {
		t.Fatal(err)
	}
	check(Missing)
	replacement := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "dev", Name: "state", UID: "new"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
	if err := k.Create(ctx, replacement); err != nil {
		t.Fatal(err)
	}
	check(Replaced)
	_, got, err := s.Volume(ctx, v.UID)
	if err != nil || got == nil || *got != pin {
		t.Fatalf("original pin: %+v, %v", got, err)
	}
}
