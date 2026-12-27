package policyservice

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

func (e *environments) GetEnvironment(ctx context.Context, request *environmentpb.GetEnvironmentRequest, options ...grpc.CallOption) (*environmentpb.GetEnvironmentResponse, error) {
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

// New serves PolicyService from a fresh database on the PostgreSQL server started by RunTests.
// Use CreateIdentityAndWait and the policy helpers for policy records.
func New(t *testing.T, namespace, clientURI string) *Fixture {
	t.Helper()
	return startFixture(t, cloneDatabase(t), namespace, []string{clientURI}, nil, peertesting.NewCA(t), workloadResolution{})
}

// NewWithWorkloadReader also admits workloadReaderURI to the real credential lookup RPC,
// for the listed credential namespaces. Use PeerFor(workloadReaderURI) for that caller.
// That role alone does not allow Identity or policy writes.
func NewWithWorkloadReader(t *testing.T, namespace, clientURI, workloadReaderURI string, workloadNamespaces []string) *Fixture {
	t.Helper()
	return NewAPIOnlyWithWorkloadReader(t, cloneDatabase(t), namespace, []string{clientURI}, nil, peertesting.NewCA(t), workloadReaderURI, workloadNamespaces)
}

// NewWithActionBoxes serves the Action Service (peertls.ActionsURI) as NewWithWorkloadReader does, and lets it
// register its boxes in boxNamespaces, as the Policy Controller's `workload_writer_namespaces.actions` does. With no
// workloadNamespaces it resolves no workloads.
func NewWithActionBoxes(t *testing.T, namespace string, workloadNamespaces, boxNamespaces []string) *Fixture {
	t.Helper()
	if len(boxNamespaces) == 0 {
		t.Fatal("PolicyService Action box writer requires box namespaces")
	}
	lookup := workloadResolution{namespaces: slices.Clone(workloadNamespaces), actionBoxes: slices.Clone(boxNamespaces)}
	if len(workloadNamespaces) != 0 {
		lookup.reader = peertls.ActionsURI
	}
	return startFixture(t, cloneDatabase(t), namespace, []string{peertls.ActionsURI}, nil, peertesting.NewCA(t), lookup)
}

// NewAPIOnly serves the production PolicyService from PostgreSQL with no Kubernetes client. The named service callers
// can read and write Identities and policy records; claimOwners names the exact service actors allowed to own Identity
// claims. The Crossplane provider remains the PolicySet and PolicyBinding manager.
func NewAPIOnly(
	t *testing.T, databaseURL, namespace string, serviceURIs []string,
	claimOwners map[string]string, ca *peertesting.CA,
) *Fixture {
	t.Helper()
	return startFixture(t, databaseURL, namespace, serviceURIs, claimOwners, ca, workloadResolution{})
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
	return startFixture(t, databaseURL, namespace, serviceURIs, claimOwners, ca,
		workloadResolution{reader: workloadReaderURI, namespaces: slices.Clone(workloadNamespaces)})
}

func startFixture(
	t *testing.T, databaseURL, namespace string, serviceURIs []string,
	claimOwners map[string]string, ca *peertesting.CA, lookup workloadResolution,
) *Fixture {
	t.Helper()
	if databaseURL == "" || namespace == "" || len(serviceURIs) == 0 || ca == nil {
		t.Fatal("PolicyService fixture requires a database, namespace, service callers, and CA")
	}
	sortedServiceURIs := slices.Clone(serviceURIs)
	slices.Sort(sortedServiceURIs)
	if len(slices.Compact(sortedServiceURIs)) != len(serviceURIs) {
		t.Fatal("PolicyService fixture service callers must be unique")
	}
	records := openRecords(t, databaseURL)
	owners := make(map[string]policyrpc.ClaimOwnerKind, len(claimOwners))
	for uri, kind := range claimOwners {
		owners[uri] = policyrpc.ClaimOwnerKind(kind)
	}
	envs := &environments{}
	peers := serve(t, namespace, records, envs, serviceURIs, owners, ca, lookup)
	dial := func(uri string) policypb.PolicyServiceClient {
		t.Helper()
		connection, err := peers[uri].Dial()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = connection.Close() })
		return policypb.NewPolicyServiceClient(connection)
	}
	primary := serviceURIs[0]
	return &Fixture{
		t: t, namespace: namespace, peer: peers[primary], peers: peers,
		policy: dial(primary), manager: dial(peertls.CrossplaneProviderAgentplaneURI),
		records: records, databaseURL: databaseURL, environments: envs,
	}
}

// Namespace is the policy namespace PolicyService serves.
func (f *Fixture) Namespace() string { return f.namespace }

// Peer is PolicyService as a service under test reaches it. A view that service builds from Peer is not one the
// Fixture tracks, so its write helpers do not wait for it.
func (f *Fixture) Peer() identitycache.Peer { return f.peer }

// PeerFor connects as a specific configured caller, including the workload reader.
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
func (f *Fixture) SeedDatabasePolicySet(t *testing.T, name string, spec *resourcepb.PolicySetSpec) {
	t.Helper()
	if _, err := f.policyManager(t).CreatePolicySet(t.Context(), &policypb.CreatePolicySetRequest{Name: name, Spec: spec}); err != nil {
		t.Fatal(err)
	}
}

// StoredPolicySet is a stored PolicySet record with its ownership metadata, which PolicyService does not serve.
type StoredPolicySet struct {
	Name, UID        string
	EnvironmentOwner *policypb.PolicyEnvironmentOwner
	OwnerReferences  []*kubernetespb.OwnerReference
	Spec             *resourcepb.PolicySetSpec
}

// DatabasePolicySets reads the fixture's stored PolicySet records.
func (f *Fixture) DatabasePolicySets(t *testing.T) []StoredPolicySet {
	t.Helper()
	records := f.policyRecords(t, identitystore.Set)
	result := make([]StoredPolicySet, len(records))
	for i, record := range records {
		set, ok := record.Proto.(*recordspb.PolicySet)
		if !ok {
			t.Fatalf("PolicySet %q is stored as %T", record.Name, record.Proto)
		}
		result[i] = StoredPolicySet{
			Name: record.Name, UID: record.UID.String(), Spec: set.GetSpec(),
			EnvironmentOwner: set.GetEnvironmentOwner(), OwnerReferences: set.GetOwnerReferences(),
		}
	}
	return result
}

// DatabasePolicyBindings reads the fixture's stored PolicyBinding records with their stored metadata.
func (f *Fixture) DatabasePolicyBindings(t *testing.T) []*policypb.PolicyBinding {
	t.Helper()
	records := f.policyRecords(t, identitystore.Binding)
	result := make([]*policypb.PolicyBinding, len(records))
	for i, record := range records {
		var err error
		if result[i], err = policyrpc.PolicyBindingMessage(record, f.namespace); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func (f *Fixture) policyManager(t *testing.T) policypb.PolicyServiceClient {
	t.Helper()
	if f.manager == nil {
		t.Fatal("fixture has no policy manager")
	}
	return f.manager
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
	uid := f.DatabasePolicyBinding(t, name).GetIdentity().GetUid()
	if _, err := f.policyManager(t).DeletePolicyBinding(t.Context(), &policypb.DeletePolicyBindingRequest{RecordUid: uid}); err != nil {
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
		WHERE NOT revoked AND subject_identity_name = $1 AND subject_identity_uid = $2 RETURNING uid`, identity.Name, uid)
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

// NewWithEnvironmentWriter allows the controller to inspect registrations in its test namespace.
func NewWithEnvironmentWriter(t *testing.T, namespace string) *Fixture {
	return startFixture(t, cloneDatabase(t), namespace, []string{peertls.SandboxControllerURI}, nil, peertesting.NewCA(t), workloadResolution{environments: []string{namespace}})
}
