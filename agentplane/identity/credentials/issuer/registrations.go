package issuer

import (
	"context"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Registrations is the issuer's view of registration metadata. Certificates and Secrets always
// go through the Kubernetes client. UpdateStatus must compare both the UID and version of the
// supplied observation, and reject stale writes with Conflict.
type Registrations interface {
	Get(ctx context.Context, key types.NamespacedName) (*workloadapi.WorkloadCredential, error)
	List(ctx context.Context, namespace string) ([]workloadapi.WorkloadCredential, error)
	UpdateStatus(ctx context.Context, record *workloadapi.WorkloadCredential, status workloadapi.WorkloadCredentialStatus) error
}

type nativeRegistrations struct{ client client.Client }

func (r nativeRegistrations) Get(ctx context.Context, key types.NamespacedName) (*workloadapi.WorkloadCredential, error) {
	record := new(workloadapi.WorkloadCredential)
	return record, r.client.Get(ctx, key, record)
}

func (r nativeRegistrations) List(ctx context.Context, namespace string) ([]workloadapi.WorkloadCredential, error) {
	var result workloadapi.WorkloadCredentialList
	if err := r.client.List(ctx, &result, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	return result.Items, nil
}

func (r nativeRegistrations) UpdateStatus(ctx context.Context, record *workloadapi.WorkloadCredential, status workloadapi.WorkloadCredentialStatus) error {
	update := record.DeepCopy()
	update.Status = status
	return r.client.Status().Update(ctx, update)
}

func (r *Reconciler) registrations() Registrations {
	if r.Registrations != nil {
		return r.Registrations
	}
	return nativeRegistrations{r.Client}
}
