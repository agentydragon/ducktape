package policyservice

import (
	"context"
	"errors"
	"testing"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type migratingWorkloadClient struct {
	client.WithWatch
	store *identitystore.Store
}

func (r migratingWorkloadClient) Get(ctx context.Context, key client.ObjectKey, object client.Object, opts ...client.GetOption) error {
	record, isWorkload := object.(*workloadapi.WorkloadCredential)
	if !isWorkload {
		return r.WithWatch.Get(ctx, key, object, opts...)
	}
	authority, err := r.store.RegistrationAuthority(ctx)
	if err != nil {
		return err
	}
	if authority.Phase == "kubernetes" {
		return r.store.WithNativeWorkloadAuthority(ctx, authority.Epoch, func() error {
			return r.WithWatch.Get(ctx, key, object, opts...)
		})
	}
	row, err := r.store.WorkloadRegistrationAt(ctx, authority.Epoch, key.Namespace, key.Name)
	if errors.Is(err, identitystore.ErrRegistrationNotFound) {
		return apierrors.NewNotFound(schema.GroupResource{Resource: "workloadcredentials"}, key.Name)
	}
	if err != nil {
		return err
	}
	*record = *row.Record
	return nil
}

// MigratingWorkloads runs the registration authority transition for an integration fixture, never
// a production client. The caller controls the Kubernetes fixture and stops its writers itself.
func (f *Fixture) MigratingWorkloads(native client.WithWatch) client.WithWatch {
	return migratingWorkloadClient{WithWatch: native, store: f.records}
}

func (f *Fixture) ImportWorkloads(t *testing.T, records ...*workloadapi.WorkloadCredential) {
	t.Helper()
	if err := f.records.ImportFrozenWorkloadRegistrations(t.Context(), 1, "isolated-fixture", records); err != nil {
		t.Fatal(err)
	}
}

func (f *Fixture) RevokeMigratedWorkload(t *testing.T, namespace, name string) {
	t.Helper()
	row, err := f.records.WorkloadRegistration(t.Context(), namespace, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.records.RevokeWorkloadRegistration(t.Context(), 2, row.Version); err != nil {
		t.Fatal(err)
	}
}
