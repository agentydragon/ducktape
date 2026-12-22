package sandboxcontroller

import (
	"context"
	"encoding/json"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/volumebacking"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// createClaim records layout with the claim, before its identity is persisted on the Sandbox.
func (r *KubernetesBackend) createClaim(ctx context.Context, sandbox *sandboxapi.Sandbox, name string, spec corev1.PersistentVolumeClaimSpec, annotation string, record any) (*corev1.PersistentVolumeClaim, error) {
	encoded, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: sandbox.Namespace,
			Labels:      sandboxLabels(sandbox),
			Annotations: map[string]string{annotation: string(encoded)},
		},
		Spec: *spec.DeepCopy(),
	}
	if err := r.createChild(ctx, sandbox, "PersistentVolumeClaim", pvc); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return r.claim(ctx, sandbox, name)
		}
		return nil, err
	}
	return pvc, nil
}

func (r *KubernetesBackend) claim(ctx context.Context, sandbox *sandboxapi.Sandbox, name string) (*corev1.PersistentVolumeClaim, error) {
	return volumebacking.ReadClaim(ctx, r.uncached, client.ObjectKey{Namespace: sandbox.Namespace, Name: name})
}

func checkAttachedClaim(pvc *corev1.PersistentVolumeClaim, uid string, layout templatespec.VolumeLayout) *unready {
	if err := volumebacking.ValidateAttachment(pvc, uid, layout); err != nil {
		return layoutMismatch(err.Error())
	}
	return nil
}
