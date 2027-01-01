// Package policyservice serves the real Policy Controller RPC implementation over PostgreSQL.
package policyservice

import (
	"maps"
	"slices"
	"sync"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/grpc"
)

type forTestKey struct {
	t         *testing.T
	namespace string
	clientURI string
}

var fixturesForTest sync.Map

// ForTest shares one PolicyService for a test, policy namespace and caller. Subtests
// have separate fixtures. Use New for independent services within the same test.
func ForTest(t *testing.T, namespace, clientURI string) *Fixture {
	t.Helper()
	key := forTestKey{t, namespace, clientURI}
	if fixture, ok := fixturesForTest.Load(key); ok {
		return fixture.(*Fixture)
	}
	fixture := New(t, namespace, clientURI)
	fixturesForTest.Store(key, fixture)
	t.Cleanup(func() { fixturesForTest.Delete(key) })
	return fixture
}

// database is the PostgreSQL server of the package's RunTests.
var database *postgres.Database

// RunTests migrates the PostgreSQL identity template once and gives each PolicyService
// its own clone. Call it from TestMain around m.Run or the package's own PostgreSQL setup.
// The test target needs `requires_docker`.
func RunTests(run func() int) int {
	return postgres.RunIntegrationTests(run, identitystore.Up, &database)
}

func cloneDatabase(t *testing.T) string {
	t.Helper()
	if database == nil {
		t.Fatal("PolicyService requires PostgreSQL: call policyservice.RunTests from TestMain")
	}
	return database.Clone(t)
}

func openRecords(t *testing.T, databaseURL string) *identitystore.Store {
	t.Helper()
	store, err := identitystore.Open(t.Context(), databaseURL, 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Listen(t.Context()); err != nil {
		t.Fatal(err)
	}
	return store
}

// ServeClaimOwner serves PolicyService. Identity records and claims live in PostgreSQL.
// ownerURI reads and writes Identities, and owns the claims of ownerKind (`environment`, `session` or `connection`).
func ServeClaimOwner(t *testing.T, namespace, ownerURI, ownerKind string) identitycache.Peer {
	t.Helper()
	kind := policyrpc.ClaimOwnerKind(ownerKind)
	if err := kind.Validate(); err != nil {
		t.Fatal(err)
	}
	records := openRecords(t, cloneDatabase(t))
	peers := serve(t, namespace, records, nil, []string{ownerURI}, map[string]policyrpc.ClaimOwnerKind{ownerURI: kind}, peertesting.NewCA(t), workloadResolution{}, false)
	return peers[ownerURI]
}

type workloadResolution struct {
	reader     string
	namespaces []string
	// actionBoxes are where the Action Service registers its boxes.
	actionBoxes  []string
	environments []string
}

func fixtureGrants(writers []string) policyrpc.DirectServiceMethods {
	readMethods := []string{
		policypb.PolicyService_GetIdentity_FullMethodName,
		policypb.PolicyService_GetPolicyBinding_FullMethodName,
		policypb.PolicyService_GetPolicySet_FullMethodName,
		policypb.PolicyService_ListPolicyBindings_FullMethodName,
		policypb.PolicyService_ListPolicySetNames_FullMethodName,
		policypb.PolicyService_ResolvePolicySetReferences_FullMethodName,
		policypb.PolicyService_WatchIdentities_FullMethodName,
		policypb.PolicyService_WatchPolicyBindings_FullMethodName,
		policypb.PolicyService_WatchPolicySets_FullMethodName,
	}
	grants := make(policyrpc.DirectServiceMethods)
	for _, writer := range writers {
		methods := slices.Clone(readMethods)
		if writer == peertls.ActionsURI {
			methods = []string{
				policypb.PolicyService_GetIdentity_FullMethodName,
				policypb.PolicyService_ResolveIdentityReference_FullMethodName,
				policypb.PolicyService_WatchIdentities_FullMethodName,
				policypb.PolicyService_WatchPolicyBindings_FullMethodName,
				policypb.PolicyService_WatchPolicySets_FullMethodName,
			}
		}
		grants[writer] = append(methods,
			policypb.PolicyService_CreateIdentity_FullMethodName,
			policypb.PolicyService_DeleteIdentity_FullMethodName,
			policypb.PolicyService_GrantIdentityPolicyBinding_FullMethodName,
			policypb.PolicyService_RevokeIdentityPolicyBinding_FullMethodName,
		)
		// Mirror the production condition owners when they are a fixture reader.
		switch writer {
		case peertls.EnvironmentControllerURI, peertls.ControlPlaneObserverURI, peertls.SessionsURI:
			grants[writer] = append(grants[writer], policypb.PolicyService_ReportPolicyBindingCondition_FullMethodName)
		case peertls.EgressProxyURI:
			grants[writer] = append(grants[writer], policypb.PolicyService_WatchEgressCredentials_FullMethodName)
		}
	}
	crossplane := peertls.CrossplaneProviderAgentplaneURI
	if _, exists := grants[crossplane]; !exists {
		grants[crossplane] = slices.Clone(readMethods)
	}
	grants[crossplane] = append(grants[crossplane],
		policypb.PolicyService_CreateEgressCredential_FullMethodName,
		policypb.PolicyService_CreatePolicyBinding_FullMethodName,
		policypb.PolicyService_CreatePolicySet_FullMethodName,
		policypb.PolicyService_DeleteEgressCredential_FullMethodName,
		policypb.PolicyService_DeletePolicyBinding_FullMethodName,
		policypb.PolicyService_DeletePolicySet_FullMethodName,
		policypb.PolicyService_GetEgressCredential_FullMethodName,
		policypb.PolicyService_UpdateEgressCredential_FullMethodName,
		policypb.PolicyService_UpdatePolicyBinding_FullMethodName,
		policypb.PolicyService_UpdatePolicySet_FullMethodName,
	)
	return grants
}

// serve serves PolicyService; environments, when not nil, answers its Environment checks.
func serve(
	t *testing.T, namespace string, records *identitystore.Store, environments policyrpc.EnvironmentReader,
	writers []string, claimOwners map[string]policyrpc.ClaimOwnerKind, ca *peertesting.CA, lookup workloadResolution, actionDelegation bool,
) map[string]identitycache.Peer {
	t.Helper()
	workloadNamespaces := slices.Concat(lookup.namespaces, lookup.actionBoxes, lookup.environments)
	slices.Sort(workloadNamespaces)
	grants := fixtureGrants(writers)
	service, err := policyrpc.New(namespace, slices.Compact(workloadNamespaces), environments, grants, claimOwners, records)
	if err != nil {
		t.Fatal(err)
	}
	if lookup.reader != "" {
		if err := service.ConfigureWorkloadResolution(map[string][]string{lookup.reader: lookup.namespaces}); err != nil {
			t.Fatal(err)
		}
	}
	if len(lookup.actionBoxes)+len(lookup.environments) != 0 {
		if err := service.ConfigureWorkloadWriters(policyrpc.WorkloadWriterNamespaces{Actions: lookup.actionBoxes, Environments: lookup.environments}); err != nil {
			t.Fatal(err)
		}
	}
	if err := service.WaitCurrent(t.Context()); err != nil {
		t.Fatal(err)
	}
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	if actionDelegation {
		methods, err = methods.WithServiceDelegation(auth.ActionMethods(&policypb.PolicyService_ServiceDesc),
			[]auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, service)
		if err != nil {
			t.Fatal(err)
		}
	}
	serverSVID := ca.Issue(t, peertls.PolicyControllerURI)
	credentials, err := listener.ServerCredentialsWithServices(&listenerconfig.Listener{
		Tls:    &listenerconfig.TLS{CertFile: new(serverSVID.CertFile), KeyFile: new(serverSVID.KeyFile)},
		Spiffe: &listenerconfig.SpiffeAuth{CaFile: new(ca.RootFile)},
	}, peertls.PolicyControllerURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(methods.ServerOptions(0), grpc.Creds(credentials))...)
	policypb.RegisterPolicyServiceServer(server, service)
	target := grpcserver.Serve(t, server)
	peer := func(uri string) identitycache.Peer {
		return identitycache.Peer{Target: target, TLS: *ca.IssueClientTLS(t, uri, peertls.PolicyControllerURI)}
	}
	serviceURIs := slices.Collect(maps.Keys(grants))
	if lookup.reader != "" {
		serviceURIs = append(serviceURIs, lookup.reader)
	}
	for uri := range claimOwners {
		serviceURIs = append(serviceURIs, uri)
	}
	slices.Sort(serviceURIs)
	serviceURIs = slices.Compact(serviceURIs)
	peers := make(map[string]identitycache.Peer, len(serviceURIs))
	for _, uri := range serviceURIs {
		peers[uri] = peer(uri)
	}
	return peers
}
