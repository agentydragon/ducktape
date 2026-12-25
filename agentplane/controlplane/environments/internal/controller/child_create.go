package sandboxcontroller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const createAttempt = "agentplane.allegedly.works/create-attempt"

var errUnconfirmed = errors.New("unconfirmed child create")

// Client-go may retry a POST on Retry-After. Only retry throttling:
// a later rejection cannot settle an earlier ambiguous server failure.
type CreateTransport struct{ http.RoundTripper }

type createRequest struct{}

func (t CreateTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.RoundTripper.RoundTrip(req)
	if res != nil && res.StatusCode >= 500 && req.Context().Value(createRequest{}) != nil {
		res.Header.Del("Retry-After")
	}
	return res, err
}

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
		return fmt.Errorf("%w: %s %s for %s: need matching live child before continuing", errUnconfirmed, op.Kind, op.Attempt, key)
	}
	return k.confirmCreate(ctx, sb, child, op.Attempt)
}

// Never consume the only evidence of a launcher before its UID is durable.
// A conflicting status write leaves the attempt for live recovery.
func (k *KubernetesBackend) confirmCreate(ctx context.Context, sb *sandboxapi.Sandbox, child client.Object, attempt uuid.UUID) error {
	if pod, ok := child.(*corev1.Pod); ok && isFirecrackerPod(pod) {
		if pod.UID == "" {
			return fmt.Errorf("launcher %s has no UID", pod.Name)
		}
		bound := runtimecredentials.Binding(sb)
		bound.Kind, bound.PodUID = sandboxapi.RunnerCredentialKindPod, string(pod.UID)
		sb.Status.RunnerCredential = &bound
		if err := k.rows.WriteStatus(ctx, sb); err != nil {
			return err
		}
	}
	return k.rows.FinishChildCreate(ctx, sb.UID, attempt)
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
	err := k.client.Create(context.WithValue(ctx, createRequest{}, true), child, opts...)
	// Only definitive rejections can clear the intent without an object.
	if err == nil {
		return k.confirmCreate(ctx, sb, child, op.Attempt)
	}
	if !apierrors.IsTooManyRequests(err) && !apierrors.IsAlreadyExists(err) && !apierrors.IsInvalid(err) && !apierrors.IsForbidden(err) && !apierrors.IsUnauthorized(err) && !apierrors.IsBadRequest(err) {
		return fmt.Errorf("uncertain %s create %s: %w", kind, op.Attempt, err)
	}
	if finishErr := k.rows.FinishChildCreate(ctx, sb.UID, op.Attempt); finishErr != nil {
		return finishErr
	}
	return err
}
