package sandboxcontroller

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const fieldManager = "agentplane-sandbox-controller"

// applyOwned accepts fresh apply builders or explicit CRD intent, never a fetched object.
// An exclusive create and guarded updates keep field ownership from adopting a foreign child.
func (r *KubernetesBackend) applyOwned(ctx context.Context, environment *environmentapi.Environment, intent any, conflictReason string) (*unready, error) {
	// Normalize explicit maps too, including typed slices and integer values in CRD intent.
	fields, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&intent)
	if err != nil {
		return nil, err
	}
	desired := &unstructured.Unstructured{Object: fields}
	current := &unstructured.Unstructured{}
	current.SetGroupVersionKind(desired.GroupVersionKind())
	err = r.uncached.Get(ctx, client.ObjectKeyFromObject(desired), current)
	if apierrors.IsNotFound(err) {
		// A concurrent create is retried and checked through the uncached reader.
		return nil, r.createChild(ctx, environment, "ConfigMap", desired, client.FieldOwner(fieldManager))
	}
	if err != nil {
		return nil, err
	}
	if !ownedBy(current, environment) || !current.GetDeletionTimestamp().IsZero() {
		return &unready{reason: conflictReason, message: fmt.Sprintf("%s %s is foreign or being deleted", current.GetKind(), current.GetName())}, nil
	}
	// Both guards bind the ownership decision to the exact observed object version.
	desired.SetUID(current.GetUID())
	desired.SetResourceVersion(current.GetResourceVersion())
	return nil, r.client.Apply(ctx, client.ApplyConfigurationFromUnstructured(desired), client.FieldOwner(fieldManager), client.ForceOwnership)
}
