// Package volumebacking checks a Volume's pinned claim against the Kubernetes API.
package volumebacking

import (
	"context"
	"fmt"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type Checker struct {
	Volumes *recordstore.Store
	// APIReader must read directly from the configured cluster, bypassing informer caches.
	APIReader client.Reader
}

// Check returns a point-in-time observation. Bound describes the PVC phase;
// it cannot guarantee a successful mount or the integrity of the data.
func (c Checker) Check(ctx context.Context, uid uuid.UUID) (pb.KubernetesVolumeState, error) {
	_, pin, err := c.Volumes.Volume(ctx, uid)
	if err != nil {
		return pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_UNKNOWN, err
	}
	if pin == nil {
		return pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_PROVISIONING, nil
	}
	return CheckClaim(ctx, c.APIReader, *pin)
}

// CheckClaim reads the original claim through an uncached Kubernetes reader.
func CheckClaim(ctx context.Context, reader client.Reader, pin recordstore.ClaimPin) (pb.KubernetesVolumeState, error) {
	key := client.ObjectKey{Namespace: pin.Namespace, Name: pin.Name}
	var pvc corev1.PersistentVolumeClaim
	if err := reader.Get(ctx, key, &pvc); err != nil {
		if apierrors.IsNotFound(err) {
			return pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_MISSING, nil
		}
		return pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_UNKNOWN, fmt.Errorf("read PVC %s: %w", key, err)
	}
	if pvc.UID == "" {
		return pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_UNKNOWN, fmt.Errorf("PVC %s has no UID", key)
	}
	if string(pvc.UID) != pin.UID {
		return pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_REPLACED, nil
	}
	if !pvc.DeletionTimestamp.IsZero() {
		return pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_TERMINATING, nil
	}
	switch pvc.Status.Phase {
	case corev1.ClaimPending:
		return pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_PENDING, nil
	case corev1.ClaimBound:
		return pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_BOUND, nil
	case corev1.ClaimLost:
		return pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_LOST, nil
	default:
		return pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_UNKNOWN, fmt.Errorf("PVC %s has unrecognized phase %q", key, pvc.Status.Phase)
	}
}
