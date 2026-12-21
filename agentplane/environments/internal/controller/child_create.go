package sandboxcontroller

import (
	"context"
	"fmt"
	"maps"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const createAttempt = "agentplane.allegedly.works/create-attempt"

// Child names can be reused. Only the exact attempt on the live child
// proves that an uncertain POST completed. Absence cannot prove failure.
func (k *KubernetesBackend) recoverCreate(ctx context.Context, sb *sandboxapi.Sandbox) error {
	op, err := k.rows.PendingChildCreate(ctx, sb.UID)
	if err != nil || op == nil {
		return err
	}
	var child client.Object
	switch op.Kind {
	case "Pod":
		child = &corev1.Pod{}
	case "VirtualMachine":
		child = &kubevirtv1.VirtualMachine{}
	case "PersistentVolumeClaim":
		child = &corev1.PersistentVolumeClaim{}
	case "ConfigMap":
		child = &corev1.ConfigMap{}
	default:
		return fmt.Errorf("unknown pending create kind %q", op.Kind)
	}
	key := client.ObjectKey{Namespace: sb.Namespace, Name: op.Name}
	err = k.uncached.Get(ctx, key, child)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if err != nil || !ownedBy(child, sb) || child.GetAnnotations()[createAttempt] != op.Attempt.String() {
		return fmt.Errorf("unconfirmed %s create %s for %s: need matching live child before continuing", op.Kind, op.Attempt, key)
	}
	return k.rows.FinishChildCreate(ctx, sb.UID, op.Attempt)
}

func (k *KubernetesBackend) createChild(ctx context.Context, sb *sandboxapi.Sandbox, kind string, child client.Object, opts ...client.CreateOption) error {
	op := recordstore.ChildCreate{Kind: kind, Name: child.GetName(), Attempt: uuid.New()}
	annotations := maps.Clone(child.GetAnnotations())
	if annotations == nil {
		annotations = make(map[string]string)
	}
	annotations[createAttempt] = op.Attempt.String()
	child.SetAnnotations(annotations)
	if err := k.rows.BeginChildCreate(ctx, sb, op); err != nil {
		return err
	}
	err := k.client.Create(ctx, child, opts...)
	// Only definitive rejections can clear the intent without an object.
	if err != nil && !apierrors.IsAlreadyExists(err) && !apierrors.IsInvalid(err) && !apierrors.IsForbidden(err) && !apierrors.IsUnauthorized(err) && !apierrors.IsBadRequest(err) {
		return fmt.Errorf("uncertain %s create %s: %w", kind, op.Attempt, err)
	}
	if finishErr := k.rows.FinishChildCreate(ctx, sb.UID, op.Attempt); finishErr != nil {
		return finishErr
	}
	return err
}
