package policyservice

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	workloadidentitytesting "github.com/agentydragon/ducktape/agentplane/identity/credentials/testing"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/workloadprovisioner"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// WorkloadRecords supports certificate resolution and provisioning checks.
func (f *Fixture) WorkloadRecords() interface {
	resolver.Records
	Get(context.Context, string, string) (registration.Registration, error)
} {
	return policyrpc.IssuerRecords(f.records)
}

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
	return requester.ForRecords(policyrpc.IssuerRecords(f.records))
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
	return workloadprovisioner.ReconcileOnce(ctx, policyrpc.IssuerRecords(f.records), []string{namespace}, objects, objects, testWorkloadIssuer)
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
	driver, err := workloadprovisioner.NewDriver(policyrpc.IssuerRecords(f.records), time.Second, changes, nil, []string{namespace}, objects, reader, testWorkloadIssuer)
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
	f.RegisterWorkload(t, &registration.Registration{
		Namespace: id.Namespace, Name: id.Name,
		Subject: registration.Identity{Name: identity.Name, UID: types.UID(identity.UID)},
		Status:  registration.Status{CredentialID: id.CredentialID},
	})
	return uri
}

// RegisterWorkload stores a new registration with record's holder, subject and binding, as a requester's request
// would, then record's status, as the issuer would report it, and sets record to what is stored. A record without a
// holder is held by a test standing workload declaration.
func (f *Fixture) RegisterWorkload(t *testing.T, record *registration.Registration) {
	t.Helper()
	created := registration.Registration{
		Namespace: record.Namespace, Name: record.Name, Holder: record.Holder, Subject: record.Subject, Binding: record.Binding,
	}
	if created.Holder == nil {
		created.Holder = registration.Standing{DeclarationUID: "test-declaration-uid"}
	}
	if _, err := f.records.CreateWorkloadRegistration(t.Context(), created); err != nil {
		t.Fatalf("register workload %s/%s: %v", record.Namespace, record.Name, err)
	}
	if record.Status != (registration.Status{}) {
		f.ReportWorkload(t, record.Namespace, record.Name, record.Status)
	}
	*record = f.Workload(t, record.Namespace, record.Name)
}

// ReportWorkload replaces the status of the current registration of namespace/name, as the issuer would. Its
// ObservedGeneration is set to the registration's.
func (f *Fixture) ReportWorkload(t *testing.T, namespace, name string, status registration.Status) {
	t.Helper()
	current := f.Workload(t, namespace, name)
	status.ObservedGeneration = current.Generation
	if err := f.records.ReportWorkloadRegistration(t.Context(), current, status); err != nil {
		t.Fatalf("report workload %s/%s: %v", namespace, name, err)
	}
}

// RevokeWorkload revokes the current registration of namespace/name, as deleting its owner would.
func (f *Fixture) RevokeWorkload(t *testing.T, namespace, name string) {
	t.Helper()
	if err := f.records.RevokeWorkloadRegistration(t.Context(), f.Workload(t, namespace, name)); err != nil {
		t.Fatalf("revoke workload %s/%s: %v", namespace, name, err)
	}
}

// Workload reads the current registration of namespace/name.
func (f *Fixture) Workload(t *testing.T, namespace, name string) registration.Registration {
	t.Helper()
	record, err := f.records.WorkloadRegistration(t.Context(), namespace, name)
	if err != nil {
		t.Fatalf("read workload %s/%s: %v", namespace, name, err)
	}
	return record
}

// UpdateWorkload replaces the subject and binding of the current registration of namespace/name, as its requester
// would. Leaving an accepted binding clears the issued credential.
func (f *Fixture) UpdateWorkload(t *testing.T, namespace, name string, subject registration.Identity, binding registration.Binding) {
	t.Helper()
	current := f.Workload(t, namespace, name)
	current.Subject, current.Binding = subject, binding
	if err := f.records.UpdateWorkloadRegistration(t.Context(), current); err != nil {
		t.Fatalf("update workload %s/%s: %v", namespace, name, err)
	}
}
