package policyservice

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// waitTimeout bounds a wait for a view to observe a write; a view that has not caught up by then is wedged.
const waitTimeout = 30 * time.Second

// Fixture is the production PolicyService over PostgreSQL, plus every Identity view tests read through it. Once a
// view runs, tests change Identities only through its helpers, which write and then wait until every view the Fixture
// handed out has observed the write.
type Fixture struct {
	t         *testing.T
	namespace string
	peer      identitycache.Peer
	peers     map[string]identitycache.Peer
	policy    policypb.PolicyServiceClient
	manager   policypb.PolicyServiceClient
	// records holds the policy records of this fixture, in the database at databaseURL.
	records     *identitystore.Store
	databaseURL string
	objects     client.WithWatch
	// environments answers the Sandbox checks.
	environments *environments

	mu    sync.Mutex
	views []*identitycache.Cache
}

// environments is the EnvironmentService the Sandbox checks read once a test names one. Until then they answer
// Unavailable, as a Policy Controller reading no EnvironmentService does.
type environments struct {
	mu     sync.Mutex
	reader environmentpb.EnvironmentServiceClient
}

func (e *environments) GetEnvironment(ctx context.Context, request *environmentpb.GetEnvironmentRequest, options ...grpc.CallOption) (*environmentpb.EnvironmentDescriptor, error) {
	e.mu.Lock()
	reader := e.reader
	e.mu.Unlock()
	if reader == nil {
		return nil, status.Error(codes.Unavailable, "the test names no EnvironmentService")
	}
	return reader.GetEnvironment(ctx, request, options...)
}

// ReadEnvironmentsFrom has the Sandbox checks (launcher grants, Sandbox grants and Sandbox workload registrations)
// read Environments from reader, a client of EnvironmentService as the Policy Controller.
func (f *Fixture) ReadEnvironmentsFrom(reader environmentpb.EnvironmentServiceClient) {
	f.environments.mu.Lock()
	defer f.environments.mu.Unlock()
	f.environments.reader = reader
}

// New serves PolicyService from PostgreSQL, using objects for live Kubernetes APIs.
// Use CreateIdentityAndWait and the policy helpers for policy records.
func New(t *testing.T, objects client.WithWatch, namespace, clientURI string) *Fixture {
	t.Helper()
	fixture, _ := newServedFixture(t, objects, namespace, clientURI, workloadResolution{})
	return fixture
}

// NewWithWorkloadReader also admits workloadReaderURI to the real credential lookup RPC,
// for the listed credential namespaces. That role alone does not allow Identity or policy writes.
func NewWithWorkloadReader(t *testing.T, objects client.WithWatch, namespace, clientURI, workloadReaderURI string, workloadNamespaces []string) (*Fixture, identitycache.Peer) {
	t.Helper()
	return newServedFixture(t, objects, namespace, clientURI, workloadResolution{reader: workloadReaderURI, namespaces: workloadNamespaces})
}

// NewWithActionBoxes serves the Action Service (peertls.ActionsURI) as NewWithWorkloadReader does, and lets it
// register its boxes in boxNamespaces, as the Policy Controller's `workload_writer_namespaces.actions` does. With no
// workloadNamespaces it resolves no workloads.
func NewWithActionBoxes(t *testing.T, objects client.WithWatch, namespace string, workloadNamespaces, boxNamespaces []string) *Fixture {
	t.Helper()
	if len(boxNamespaces) == 0 {
		t.Fatal("PolicyService Action box writer requires box namespaces")
	}
	lookup := workloadResolution{namespaces: slices.Clone(workloadNamespaces), actionBoxes: slices.Clone(boxNamespaces)}
	if len(workloadNamespaces) != 0 {
		lookup.reader = peertls.ActionsURI
	}
	fixture, _ := newServedFixture(t, objects, namespace, peertls.ActionsURI, lookup)
	return fixture
}

func newServedFixture(t *testing.T, objects client.WithWatch, namespace, clientURI string, lookup workloadResolution) (*Fixture, identitycache.Peer) {
	t.Helper()
	records, databaseURL := openRecords(t)
	sandboxes := &environments{}
	peer, managerPeer, lookupPeer := serve(t, namespace, records, sandboxes, nil, clientURI, lookup)
	connection, err := peer.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	f := &Fixture{
		t: t, namespace: namespace, peer: peer,
		peers:  map[string]identitycache.Peer{clientURI: peer, peertls.CrossplaneProviderAgentplaneURI: managerPeer},
		policy: policypb.NewPolicyServiceClient(connection), records: records, databaseURL: databaseURL, objects: objects,
		environments: sandboxes,
	}
	{
		manager, err := managerPeer.Dial()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = manager.Close() })
		f.manager = policypb.NewPolicyServiceClient(manager)
	}
	return f, lookupPeer
}

// NewAPIOnly serves the production PolicyService from PostgreSQL with no Kubernetes client. The named service callers
// can read and write Identities and policy records; claimOwners names the exact service actors allowed to own Identity
// claims. The Crossplane provider remains the PolicySet and PolicyBinding manager.
func NewAPIOnly(
	t *testing.T, databaseURL, namespace string, serviceURIs []string,
	claimOwners map[string]string, ca *peertesting.CA,
) *Fixture {
	t.Helper()
	return newAPIOnly(t, databaseURL, namespace, serviceURIs, claimOwners, ca, workloadResolution{})
}

// NewAPIOnlyWithWorkloadReader serves the production PolicyService without a Kubernetes API client and grants one
// service caller a namespace-scoped workload lookup. RegisterWorkload stores the registrations it resolves.
func NewAPIOnlyWithWorkloadReader(
	t *testing.T, databaseURL, namespace string, serviceURIs []string,
	claimOwners map[string]string, ca *peertesting.CA, workloadReaderURI string, workloadNamespaces []string,
) *Fixture {
	t.Helper()
	if workloadReaderURI == "" || len(workloadNamespaces) == 0 {
		t.Fatal("API-only PolicyService workload reader requires a service caller and namespaces")
	}
	return newAPIOnly(t, databaseURL, namespace, serviceURIs, claimOwners, ca,
		workloadResolution{reader: workloadReaderURI, namespaces: slices.Clone(workloadNamespaces)})
}

func newAPIOnly(
	t *testing.T, databaseURL, namespace string, serviceURIs []string,
	claimOwners map[string]string, ca *peertesting.CA, lookup workloadResolution,
) *Fixture {
	t.Helper()
	if databaseURL == "" || namespace == "" || len(serviceURIs) == 0 || ca == nil {
		t.Fatal("API-only PolicyService fixture requires a database, namespace, service callers, and CA")
	}
	serviceURIs = slices.Clone(serviceURIs)
	sortedServiceURIs := slices.Clone(serviceURIs)
	slices.Sort(sortedServiceURIs)
	if len(slices.Compact(sortedServiceURIs)) != len(serviceURIs) {
		t.Fatal("API-only PolicyService fixture service callers must be unique")
	}
	records, err := identitystore.Open(t.Context(), databaseURL, 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = records.Close() })
	if err := records.Listen(t.Context()); err != nil {
		t.Fatal(err)
	}
	startRegistrations(t, records)
	readers := slices.Clone(serviceURIs)
	if !slices.Contains(readers, peertls.CrossplaneProviderAgentplaneURI) {
		readers = append(readers, peertls.CrossplaneProviderAgentplaneURI)
	}
	managers := []string{peertls.CrossplaneProviderAgentplaneURI}
	owners := make(map[string]policyrpc.ClaimOwnerKind, len(claimOwners))
	for uri, kind := range claimOwners {
		owners[uri] = policyrpc.ClaimOwnerKind(kind)
	}
	sandboxes := &environments{}
	peers := serveConfigured(t, namespace, records, sandboxes, readers, serviceURIs, managers, owners, ca, lookup)
	primary := serviceURIs[0]
	connection, err := peers[primary].Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	managerConnection, err := peers[peertls.CrossplaneProviderAgentplaneURI].Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = managerConnection.Close() })
	return &Fixture{
		t: t, namespace: namespace, peer: peers[primary], peers: peers,
		policy: policypb.NewPolicyServiceClient(connection), manager: policypb.NewPolicyServiceClient(managerConnection),
		records: records, databaseURL: databaseURL, environments: sandboxes,
	}
}

// Namespace is the policy namespace PolicyService serves.
func (f *Fixture) Namespace() string { return f.namespace }

// Peer is PolicyService as a service under test reaches it. A view that service builds from Peer is not one the
// Fixture tracks, so its write helpers do not wait for it.
func (f *Fixture) Peer() identitycache.Peer { return f.peer }

// PeerFor is PolicyService as one exact service caller reaches it. It is available on fixtures that configure more
// than one service caller.
func (f *Fixture) PeerFor(serviceURI string) identitycache.Peer {
	f.t.Helper()
	peer, ok := f.peers[serviceURI]
	if !ok {
		f.t.Fatalf("PolicyService fixture has no peer for %q", serviceURI)
	}
	return peer
}

// Policy is the fixture's authenticated PolicyService client.
func (f *Fixture) Policy() policypb.PolicyServiceClient { return f.policy }

// Manager is the fixture's authenticated policy manager.
func (f *Fixture) Manager() policypb.PolicyServiceClient { return f.manager }

// Client is the Kubernetes client for live resources and policy objects.
func (f *Fixture) Client() client.WithWatch { return f.objects }

// View starts an Identity view of PolicyService, current on return, and tracks it: every write helper waits for it.
func (f *Fixture) View() *identitycache.Cache {
	f.t.Helper()
	view, stop, err := identitycache.Start(f.t.Context(), f.peer, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(stop)
	if err := view.WaitCurrent(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.views = append(f.views, view)
	return view
}

// SeedDatabasePolicySet writes a starting PolicySet as the fixture's policy manager.
func (f *Fixture) SeedDatabasePolicySet(t *testing.T, name string, spec policyapi.PolicySetSpec) {
	t.Helper()
	if f.manager == nil {
		t.Fatal("fixture has no policy manager")
	}
	wire := &resourcepb.PolicySetSpec{}
	encodeSpec(t, spec, wire)
	if _, err := f.manager.CreatePolicySet(t.Context(), &policypb.CreatePolicySetRequest{Name: name, Spec: wire}); err != nil {
		t.Fatal(err)
	}
}

// DatabasePolicySets reads the fixture's policy records with their stored metadata.
func (f *Fixture) DatabasePolicySets(t *testing.T) []policyapi.PolicySet {
	t.Helper()
	records := f.policyRecords(t, identitystore.Set)
	result := make([]policyapi.PolicySet, len(records))
	for i, record := range records {
		if err := record.Decode(&result[i]); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

// DatabasePolicyBindings reads the fixture's binding records with their stored metadata.
func (f *Fixture) DatabasePolicyBindings(t *testing.T) []policyapi.PolicyBinding {
	t.Helper()
	records := f.policyRecords(t, identitystore.Binding)
	result := make([]policyapi.PolicyBinding, len(records))
	for i, record := range records {
		if err := record.Decode(&result[i]); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func (f *Fixture) policyRecords(t *testing.T, kind identitystore.PolicyKind) []identitystore.PolicyRecord {
	t.Helper()
	if f.records == nil {
		t.Fatal("fixture has no policy database")
	}
	records, err := f.records.Policies(t.Context(), kind)
	if err != nil {
		t.Fatal(err)
	}
	return records
}

// DeleteDatabasePolicyBinding simulates an operator deleting a grant out of band.
func (f *Fixture) DeleteDatabasePolicyBinding(t *testing.T, name string) {
	t.Helper()
	if f.manager == nil {
		t.Fatal("fixture has no policy manager")
	}
	observed, err := f.manager.GetPolicyBinding(t.Context(), &policypb.GetPolicyBindingRequest{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	uid := observed.GetBinding().GetIdentity().GetUid()
	if _, err := f.manager.DeletePolicyBinding(t.Context(), &policypb.DeletePolicyBindingRequest{Name: name, RecordUid: uid}); err != nil {
		t.Fatal(err)
	}
}

// CreateIdentityAndWait creates an Identity through PolicyService and returns once every view has it.
func (f *Fixture) CreateIdentityAndWait(t *testing.T, name string) auth.Identity {
	t.Helper()
	response, err := f.policy.CreateIdentity(t.Context(), &policypb.CreateIdentityRequest{Name: name, Description: "test Identity " + name})
	if err != nil {
		t.Fatalf("create Identity %q: %v", name, err)
	}
	f.waitAll(t, identitycache.Created(response.GetIdentity()))
	return auth.Identity{Name: name, UID: response.GetIdentity().GetIdentity().GetUid()}
}

// DeleteIdentityAndWait deletes identity through PolicyService and returns once every view has dropped it. It fails
// where PolicyService refuses: an Identity named by a PolicyBinding it does not own, or one a
// workload registration acts as. DeleteOutOfBandAndWait deletes those.
func (f *Fixture) DeleteIdentityAndWait(t *testing.T, identity auth.Identity) {
	t.Helper()
	if _, err := f.policy.DeleteIdentity(t.Context(), &policypb.DeleteIdentityRequest{Namespace: f.namespace, Name: identity.Name, Uid: identity.UID}); err != nil {
		t.Fatalf("delete Identity %+v: %v", identity, err)
	}
	f.waitAll(t, identitycache.Gone(identity.Name, identity.UID))
}

// DeleteOutOfBandAndWait deletes an Identity directly from the database, and waits for every view to drop it.
func (f *Fixture) DeleteOutOfBandAndWait(t *testing.T, identity auth.Identity) {
	t.Helper()
	f.deleteOutOfBand(t, identity)
	f.waitAll(t, identitycache.Gone(identity.Name, identity.UID))
}

// ReplaceIdentityAndWait replaces an Identity directly in the database and waits for every view to see its successor.
// A reader may see the name absent in between.
func (f *Fixture) ReplaceIdentityAndWait(t *testing.T, identity auth.Identity) auth.Identity {
	t.Helper()
	f.deleteOutOfBand(t, identity)
	record, err := f.records.Create(t.Context(), identity.Name, "replacement Identity "+identity.Name, nil)
	if err != nil {
		t.Fatalf("create successor of Identity %+v: %v", identity, err)
	}
	created := auth.Identity{Name: record.Name, UID: record.UID.String()}
	f.waitAll(t, identitycache.Gone(identity.Name, identity.UID))
	f.waitAll(t, identitycache.Created(&policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: f.namespace, Name: created.Name, Uid: created.UID}}))
	return created
}

// deleteOutOfBand deletes identity as a direct database edit would, past the store's refusal to delete an Identity that
// live workload registrations name. Those registrations stay live.
func (f *Fixture) deleteOutOfBand(t *testing.T, identity auth.Identity) {
	t.Helper()
	uid, err := uuid.Parse(identity.UID)
	if err != nil {
		t.Fatalf("Identity %+v has no database UID: %v", identity, err)
	}
	db, err := postgres.Open(t.Context(), f.databaseURL, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hidden, err := db.QueryContext(t.Context(), `UPDATE workload_registration SET revoked = true
		WHERE NOT revoked AND object #>> '{spec,subject,identity,name}' = $1
		AND COALESCE(object #>> '{spec,subject,identity,uid}', '') IN ('', $2) RETURNING uid`, identity.Name, uid.String())
	if err != nil {
		t.Fatalf("hide the registrations naming Identity %+v: %v", identity, err)
	}
	var registrations []uuid.UUID
	for hidden.Next() {
		var registration uuid.UUID
		if err := hidden.Scan(&registration); err != nil {
			t.Fatal(err)
		}
		registrations = append(registrations, registration)
	}
	if err := hidden.Err(); err != nil {
		t.Fatal(err)
	}
	_, deleteErr := f.records.Delete(t.Context(), identity.Name, uid, false)
	for _, registration := range registrations {
		if _, err := db.ExecContext(t.Context(), `UPDATE workload_registration SET revoked = false WHERE uid = $1`, registration); err != nil {
			t.Fatalf("restore registration %s: %v", registration, err)
		}
	}
	if deleteErr != nil {
		t.Fatalf("delete Identity %+v in the store: %v", identity, deleteErr)
	}
}

func (f *Fixture) waitAll(t *testing.T, observation identitycache.Observation) {
	t.Helper()
	f.mu.Lock()
	views := append([]*identitycache.Cache(nil), f.views...)
	f.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), waitTimeout)
	defer cancel()
	for i, view := range views {
		if err := view.WaitFor(ctx, observation); err != nil {
			t.Fatalf("view %d of %d did not observe %+v: %v", i+1, len(views), observation, err)
		}
	}
}
