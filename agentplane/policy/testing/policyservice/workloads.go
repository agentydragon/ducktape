package policyservice

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	workloadidentitytesting "github.com/agentydragon/ducktape/agentplane/identity/credentials/testing"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/workloadprovisioner"
	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// registrationReader reads the fixture's registrations, as PolicyService's own resolver does.
type registrationReader struct{ store *identitystore.Store }

func (r registrationReader) Get(ctx context.Context, key client.ObjectKey, object client.Object, _ ...client.GetOption) error {
	record, ok := object.(*workloadapi.WorkloadCredential)
	if !ok {
		return fmt.Errorf("registration reader cannot read %T", object)
	}
	row, err := r.store.WorkloadRegistration(ctx, key.Namespace, key.Name)
	if errors.Is(err, identitystore.ErrRegistrationNotFound) {
		return apierrors.NewNotFound(schema.GroupResource{Resource: "workloadcredentials"}, key.Name)
	}
	if err != nil {
		return err
	}
	*record = *row.Record
	return nil
}

func (registrationReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return errors.New("registration reader cannot list")
}

// WorkloadRecords reads the fixture's current registrations by namespace and name, as a resolver does.
func (f *Fixture) WorkloadRecords() client.Reader { return registrationReader{f.records} }

// WorkloadResolver resolves workload certificates against the fixture's registrations in namespaces, checking subjects
// against identities.
func (f *Fixture) WorkloadResolver(t *testing.T, namespaces []string, identities resolver.IdentityUIDReader) *resolver.Resolver {
	t.Helper()
	resolves, err := resolver.New(f.WorkloadRecords(), namespaces, identities)
	if err != nil {
		t.Fatal(err)
	}
	return resolves
}

// SVIDResolver admits workload certificates in namespaces against the fixture's registrations, checking subjects
// against identities.
func (f *Fixture) SVIDResolver(t *testing.T, namespaces []string, identities resolver.IdentityUIDReader) *auth.SVIDResolver {
	t.Helper()
	svids, err := auth.NewSVIDResolverWithRecords(f.WorkloadResolver(t, namespaces, identities))
	if err != nil {
		t.Fatal(err)
	}
	return svids
}

// testWorkloadIssuer is the ClusterIssuer the fixture's provisioner names in Certificates.
const testWorkloadIssuer = "test-workload-issuer"

// WorkloadLifecycle requests and inspects the fixture's registrations as PolicyService does behind its workload writer
// RPCs, for owners' tests that serve no RPC.
func (f *Fixture) WorkloadLifecycle(t *testing.T) requester.Lifecycle {
	t.Helper()
	records, err := policyrpc.OpenPostgresIssuerRecords(t.Context(), f.records)
	if err != nil {
		t.Fatal(err)
	}
	return requester.ForRecords(records)
}

// ProvisionWorkloads runs the Policy Controller's workload provisioner once over the fixture's registrations in
// namespace, writing Certificates through objects.
func (f *Fixture) ProvisionWorkloads(t *testing.T, objects client.Client, namespace string) {
	t.Helper()
	if err := f.provision(t.Context(), objects, namespace); err != nil {
		t.Fatal(err)
	}
}

func (f *Fixture) provision(ctx context.Context, objects client.Client, namespace string) error {
	records, err := policyrpc.OpenPostgresIssuerRecords(ctx, f.records)
	if err != nil {
		return err
	}
	return workloadprovisioner.ReconcileOnce(ctx, records, []string{namespace}, objects, objects, testWorkloadIssuer)
}

// WorkloadProvisioner is the Policy Controller's workload provisioner over the fixture's registrations in namespace,
// woken by every registration change, for a test's manager to run. It writes Certificates through objects and reads
// them through reader.
func (f *Fixture) WorkloadProvisioner(t *testing.T, objects client.Client, reader client.Reader, namespace string) manager.Runnable {
	t.Helper()
	changes, unsubscribe, err := f.records.SubscribeRegistrations()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unsubscribe)
	open := func(ctx context.Context) (workloadprovisioner.AuthorityRecords, error) {
		return policyrpc.OpenPostgresIssuerRecords(ctx, f.records)
	}
	driver, err := workloadprovisioner.NewDriver(open, time.Second, changes, []string{namespace}, objects, reader, testWorkloadIssuer)
	if err != nil {
		t.Fatal(err)
	}
	return driver
}

// Issuance issues the fixture's registrations in namespace as the Policy Controller's provisioner would, writing
// Certificates and Secrets through objects, which must read the API server directly; it plays cert-manager with ca.
func (f *Fixture) Issuance(objects client.Client, ca *transporttesting.CA, namespace string) workloadidentitytesting.Issuance {
	return workloadidentitytesting.Issuance{
		Objects: objects, CA: ca, Namespace: namespace,
		Provision: func(ctx context.Context) error { return f.provision(ctx, objects, namespace) },
	}
}

// RegisterStandingWorkload registers an issued credential for an Identity without a Pod binding.
// It returns the URI to put in the caller's certificate.
func (f *Fixture) RegisterStandingWorkload(t *testing.T, identity auth.Identity, id workloadid.ID) string {
	t.Helper()
	uri, err := id.URI()
	if err != nil {
		t.Fatal(err)
	}
	f.RegisterWorkload(t, &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: id.Namespace, Name: id.Name},
		Spec: workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{
			Identity: &workloadapi.IdentitySubject{Name: identity.Name, UID: types.UID(identity.UID)},
		}},
		Status: workloadapi.WorkloadCredentialStatus{CredentialID: id.CredentialID, URI: uri},
	})
	return uri
}

// RegisterWorkload stores a new registration with record's metadata and spec, as a requester's request would, then
// record's status, as the issuer would report it. It sets record's UID to the stored one. A record without labels
// is held by a test standing workload declaration.
func (f *Fixture) RegisterWorkload(t *testing.T, record *workloadapi.WorkloadCredential) {
	t.Helper()
	status := record.Status
	created := record.DeepCopy()
	created.UID, created.Generation, created.Status = types.UID(uuid.NewString()), 1, workloadapi.WorkloadCredentialStatus{}
	if len(created.Labels) == 0 {
		created.Labels = map[string]string{requester.UnownedLabel: "true", identitystore.StandingWorkloadLabel: "test-declaration-uid"}
	}
	if _, err := f.records.CreateWorkloadRegistration(t.Context(), f.registrationEpoch(t), created); err != nil {
		t.Fatalf("register workload %s/%s: %v", record.Namespace, record.Name, err)
	}
	record.UID, record.Generation = created.UID, created.Generation
	if status.CredentialID != "" {
		f.ReportWorkload(t, record.Namespace, record.Name, status)
	}
}

// ReportWorkload replaces the status of the current registration of namespace/name, as the issuer would. Its
// ObservedGeneration is set to the registration's.
func (f *Fixture) ReportWorkload(t *testing.T, namespace, name string, status workloadapi.WorkloadCredentialStatus) {
	t.Helper()
	row := f.registration(t, namespace, name)
	status.ObservedGeneration = row.Record.Generation
	status.Conditions = slices.Clone(status.Conditions)
	for i := range status.Conditions {
		status.Conditions[i].ObservedGeneration = row.Record.Generation
	}
	if err := f.records.ReportWorkloadRegistration(t.Context(), f.registrationEpoch(t), namespace, name, row.Version, status); err != nil {
		t.Fatalf("report workload %s/%s: %v", namespace, name, err)
	}
}

// RevokeWorkload revokes the current registration of namespace/name, as deleting its owner would.
func (f *Fixture) RevokeWorkload(t *testing.T, namespace, name string) {
	t.Helper()
	if err := f.records.RevokeWorkloadRegistration(t.Context(), f.registrationEpoch(t), f.registration(t, namespace, name).Version); err != nil {
		t.Fatalf("revoke workload %s/%s: %v", namespace, name, err)
	}
}

// Workload reads the current registration of namespace/name.
func (f *Fixture) Workload(t *testing.T, namespace, name string) *workloadapi.WorkloadCredential {
	t.Helper()
	return f.registration(t, namespace, name).Record
}

func (f *Fixture) registration(t *testing.T, namespace, name string) identitystore.Registration {
	t.Helper()
	row, err := f.records.WorkloadRegistration(t.Context(), namespace, name)
	if err != nil {
		t.Fatalf("read workload %s/%s: %v", namespace, name, err)
	}
	return row
}

func (f *Fixture) registrationEpoch(t *testing.T) int64 {
	t.Helper()
	authority, err := f.records.RegistrationAuthority(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return authority.Epoch
}

// startRegistrations moves an opened store to PostgreSQL registrations, as the Policy Controller's start does.
func startRegistrations(t *testing.T, store *identitystore.Store) {
	t.Helper()
	if err := store.StartPostgresWorkloadRegistrations(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// UpdateWorkload replaces the spec of the current registration of namespace/name, as its requester would. Leaving
// an accepted binding clears the issued credential.
func (f *Fixture) UpdateWorkload(t *testing.T, namespace, name string, spec workloadapi.WorkloadCredentialSpec) {
	t.Helper()
	if err := f.records.UpdateWorkloadRegistration(t.Context(), f.registrationEpoch(t), namespace, name, f.registration(t, namespace, name).Version, spec); err != nil {
		t.Fatalf("update workload %s/%s: %v", namespace, name, err)
	}
}
