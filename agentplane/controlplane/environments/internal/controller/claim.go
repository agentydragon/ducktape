package controller

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/volumebacking"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func (r *KubernetesBackend) claim(ctx context.Context, environment *environmentapi.Environment, name string) (*corev1.PersistentVolumeClaim, error) {
	return volumebacking.ReadClaim(ctx, r.uncached, client.ObjectKey{Namespace: environment.Namespace, Name: name})
}

func checkAttachedClaim(pvc *corev1.PersistentVolumeClaim, uid string, layout environmentapi.VolumeLayout) *unready {
	if err := volumebacking.ValidateAttachment(pvc, uid, layout); err != nil {
		return layoutMismatch(err.Error())
	}
	return nil
}
