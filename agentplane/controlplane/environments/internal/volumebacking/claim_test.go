package volumebacking

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestCollisionChecksActualClaimBeforeAttachment(t *testing.T) {
	existing := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "workspace", Namespace: "test", UID: "live"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}}
	kube := fake.NewClientBuilder().WithObjects(existing).Build()
	desired := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: existing.Name, Namespace: existing.Namespace}}
	actual, err := CreateClaim(t.Context(), kube, kube, desired)
	if err != nil {
		t.Fatal(err)
	}
	layout := environmentapi.VolumeLayout{Type: environmentapi.DirectoryTree}
	if err := ValidateAttachment(actual, "old", layout); err == nil {
		t.Fatal("accepted replacement PVC")
	}
	if err := ValidateAttachment(actual, "live", layout); err != nil {
		t.Fatalf("pending first consumer: %v", err)
	}
	if err := ValidateAttachment(actual, "live", environmentapi.VolumeLayout{Type: environmentapi.BlockFilesystem}); err == nil {
		t.Fatal("accepted filesystem PVC for block volume")
	}
}
