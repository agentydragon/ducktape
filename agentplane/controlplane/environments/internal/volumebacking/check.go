// Package volumebacking checks a Volume's pinned claim against the Kubernetes API.
package volumebacking

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type State string

const (
	Unknown      State = "Unknown"
	Provisioning State = "Provisioning"
	Missing      State = "Missing"
	Replaced     State = "Replaced"
	Terminating  State = "Terminating"
	Pending      State = "Pending"
	Bound        State = "Bound"
	Lost         State = "Lost"
)

type Checker struct {
	Volumes *recordstore.Store
	// APIReader must read directly from the configured cluster, bypassing informer caches.
	APIReader client.Reader
}

// Check returns a point-in-time observation. Bound describes the PVC phase;
// it cannot guarantee a successful mount or the integrity of the data.
func (c Checker) Check(ctx context.Context, uid uuid.UUID) (State, error) {
	_, pin, err := c.Volumes.Volume(ctx, uid)
	if err != nil {
		return Unknown, err
	}
	if pin == nil {
		return Provisioning, nil
	}
	return CheckClaim(ctx, c.APIReader, *pin)
}

// CheckClaim reads the original claim through an uncached Kubernetes reader.
func CheckClaim(ctx context.Context, reader client.Reader, pin recordstore.ClaimPin) (State, error) {
	key := client.ObjectKey{Namespace: pin.Namespace, Name: pin.Name}
	var pvc corev1.PersistentVolumeClaim
	if err := reader.Get(ctx, key, &pvc); err != nil {
		if apierrors.IsNotFound(err) {
			return Missing, nil
		}
		return Unknown, fmt.Errorf("read PVC %s: %w", key, err)
	}
	if pvc.UID == "" {
		return Unknown, fmt.Errorf("PVC %s has no UID", key)
	}
	if string(pvc.UID) != pin.UID {
		return Replaced, nil
	}
	if !pvc.DeletionTimestamp.IsZero() {
		return Terminating, nil
	}
	switch pvc.Status.Phase {
	case corev1.ClaimPending:
		return Pending, nil
	case corev1.ClaimBound:
		return Bound, nil
	case corev1.ClaimLost:
		return Lost, nil
	default:
		return Unknown, fmt.Errorf("PVC %s has unrecognized phase %q", key, pvc.Status.Phase)
	}
}
