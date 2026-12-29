package volumebacking

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ReadClaim returns nil only for a missing PVC. Use an uncached API reader.
func ReadClaim(ctx context.Context, reader client.Reader, key client.ObjectKey) (*corev1.PersistentVolumeClaim, error) {
	var pvc corev1.PersistentVolumeClaim
	if err := reader.Get(ctx, key, &pvc); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	return &pvc, nil
}

// CreateClaim returns the actual claim on a name collision. The caller must
// verify ownership and the creation record before persisting a binding.
func CreateClaim(ctx context.Context, reader client.Reader, writer client.Writer, pvc *corev1.PersistentVolumeClaim) (*corev1.PersistentVolumeClaim, error) {
	key := client.ObjectKeyFromObject(pvc)
	if err := writer.Create(ctx, pvc); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return nil, err
		}
		return ReadClaim(ctx, reader, key)
	}
	return pvc, nil
}

// ClaimMode is the claim's volume mode, Filesystem when unset.
func ClaimMode(spec corev1.PersistentVolumeClaimSpec) corev1.PersistentVolumeMode {
	if spec.VolumeMode == nil {
		return corev1.PersistentVolumeFilesystem
	}
	return *spec.VolumeMode
}

// ValidateAttachment checks the pinned identity and mode before a workload mounts a claim.
func ValidateAttachment(pvc *corev1.PersistentVolumeClaim, uid string, layout environmentapi.VolumeLayout) error {
	if pvc == nil {
		return errors.New("attached claim is missing")
	}
	if uid == "" || string(pvc.UID) != uid {
		return errors.New("attached claim was replaced")
	}
	if !pvc.DeletionTimestamp.IsZero() || pvc.Status.Phase == corev1.ClaimLost {
		return errors.New("attached claim is terminating or lost")
	}
	// A WaitForFirstConsumer class needs the workload to exist before binding.
	mode := corev1.PersistentVolumeFilesystem
	if layout.Type == environmentapi.BlockFilesystem {
		mode = corev1.PersistentVolumeBlock
	}
	if ClaimMode(pvc.Spec) != mode {
		return errors.New("attached claim has the wrong volume mode")
	}
	return nil
}
