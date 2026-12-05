// Package policyservice serves the real Policy Controller RPC implementation over a test API server.
package policyservice

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/grpc"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// Serve starts the production PolicyService implementation against the API server reached by
// config. The returned peer is suitable for identitycache.Start and test service settings.
func Serve(t *testing.T, config *rest.Config, namespace, clientURI string) identitycache.Peer {
	t.Helper()
	return ServeObjects(t, objectsOf(t, config), namespace, clientURI)
}

// objectsOf is a controller-runtime client of the API server reached by config, knowing the policy types.
func objectsOf(t *testing.T, config *rest.Config) client.WithWatch {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := policyapi.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	objects, err := client.NewWithWatch(config, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	return objects
}

// NewFromConfig is New over a new client of the API server reached by config, for tests that have no client of
// their own.
func NewFromConfig(t *testing.T, config *rest.Config, namespace, clientURI string) *Fixture {
	t.Helper()
	return New(t, objectsOf(t, config), namespace, clientURI)
}

type forTestKey struct {
	t         *testing.T
	config    *rest.Config
	namespace string
	clientURI string
}

var fixturesForTest sync.Map

// ForTest is NewFromConfig, once per test: the first call from t with this config, namespace and clientURI creates
// the Fixture, and later calls from t (and its helpers) return it, so a test's services and the Identities it
// creates share one PolicyService without a Fixture parameter on every helper. Subtests are tests of their own and
// get their own Fixture. The Fixture is forgotten when t ends.
func ForTest(t *testing.T, config *rest.Config, namespace, clientURI string) *Fixture {
	t.Helper()
	key := forTestKey{t, config, namespace, clientURI}
	if fixture, ok := fixturesForTest.Load(key); ok {
		return fixture.(*Fixture)
	}
	fixture := NewFromConfig(t, config, namespace, clientURI)
	fixturesForTest.Store(key, fixture)
	t.Cleanup(func() { fixturesForTest.Delete(key) })
	return fixture
}

// ServeObjects is Serve for tests that already own a controller-runtime client, including the
// fake client. It still runs the production PolicyService implementation and its informers. clientURI may read and
// write. Identity records always live in PostgreSQL.
func ServeObjects(t *testing.T, objects client.WithWatch, namespace, clientURI string) identitycache.Peer {
	t.Helper()
	records, _ := openRecords(t)
	peer, _, _ := serve(t, objects, namespace, records, nil, clientURI, workloadResolution{})
	return peer
}

// database is the PostgreSQL server of the package's RunTests.
var database *postgres.Database

// RunTests runs a test package's tests with PolicyService Identities in PostgreSQL, one clone per served
// PolicyService. Call it from TestMain around m.Run, or around the package's own PostgreSQL setup; the test target
// needs `requires_docker`.
func RunTests(run func() int) int {
	return postgres.RunIntegrationTests(run, postgres.NoMigrations, &database)
}

// openRecords opens the Identity store of a PolicyService served now, on a new database at the returned URL.
func openRecords(t *testing.T) (*identitystore.Store, string) {
	t.Helper()
	if database == nil {
		t.Fatal("PolicyService requires PostgreSQL: call policyservice.RunTests from TestMain")
	}
	databaseURL := database.Clone(t)
	store, err := identitystore.Open(t.Context(), databaseURL, 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Listen(t.Context()); err != nil {
		t.Fatal(err)
	}
	startRegistrations(t, store)
	return store, databaseURL
}

// ServeClaimOwner serves PolicyService over an empty Kubernetes client. Identity records and claims live in PostgreSQL.
// ownerURI reads and writes Identities, and owns the claims of ownerKind (`sandbox`, `session` or `connection`).
func ServeClaimOwner(t *testing.T, namespace, ownerURI, ownerKind string) identitycache.Peer {
	t.Helper()
	kind := policyrpc.ClaimOwnerKind(ownerKind)
	if err := kind.Validate(); err != nil {
		t.Fatal(err)
	}
	records, _ := openRecords(t)
	scheme := runtime.NewScheme()
	if err := policyapi.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	peer, _, _ := serve(t, clientfake.NewClientBuilder().WithScheme(scheme).Build(), namespace, records, map[string]policyrpc.ClaimOwnerKind{ownerURI: kind}, ownerURI, workloadResolution{})
	return peer
}

type workloadResolution struct {
	reader     string
	namespaces []string
	// actionBoxes are where the Action Service registers its boxes.
	actionBoxes []string
}

func serve(t *testing.T, objects client.WithWatch, namespace string, records *identitystore.Store, claimOwners map[string]policyrpc.ClaimOwnerKind, clientURI string, lookup workloadResolution) (identitycache.Peer, identitycache.Peer, identitycache.Peer) {
	t.Helper()
	readers := []string{clientURI}
	if !slices.Contains(readers, peertls.CrossplaneProviderAgentplaneURI) {
		readers = append(readers, peertls.CrossplaneProviderAgentplaneURI)
	}
	managers := []string{peertls.CrossplaneProviderAgentplaneURI}
	peers := serveConfigured(t, objects, namespace, records, readers, []string{clientURI}, managers, claimOwners, peertesting.NewCA(t), lookup)
	var lookupPeer identitycache.Peer
	if lookup.reader != "" {
		lookupPeer = peers[lookup.reader]
	}
	return peers[clientURI], peers[peertls.CrossplaneProviderAgentplaneURI], lookupPeer
}

func serveConfigured(
	t *testing.T, objects client.WithWatch, namespace string, records *identitystore.Store,
	readers, writers, managers []string, claimOwners map[string]policyrpc.ClaimOwnerKind, ca *peertesting.CA,
	lookup workloadResolution,
) map[string]identitycache.Peer {
	t.Helper()
	var environments policyrpc.EnvironmentReader
	if objects != nil {
		environments = policyrpc.KubernetesEnvironments(objects)
	}
	workloadNamespaces := slices.Concat(lookup.namespaces, lookup.actionBoxes)
	slices.Sort(workloadNamespaces)
	service, err := policyrpc.New(namespace, slices.Compact(workloadNamespaces), environments, readers, writers, managers, claimOwners, records)
	if err != nil {
		t.Fatal(err)
	}
	if lookup.reader != "" {
		if err := service.ConfigureWorkloadResolution(map[string][]string{lookup.reader: lookup.namespaces}); err != nil {
			t.Fatal(err)
		}
	}
	if len(lookup.actionBoxes) != 0 {
		if err := service.ConfigureWorkloadWriters(policyrpc.WorkloadWriterNamespaces{Actions: lookup.actionBoxes}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = service.Start(ctx) }()
	if err := service.WaitCurrent(t.Context()); err != nil {
		t.Fatal(err)
	}
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	serverSVID := ca.Issue(t, peertls.PolicyControllerURI)
	credentials, err := (peertls.ServerTLSListener{
		Listen: ":0", CertFile: serverSVID.CertFile, KeyFile: serverSVID.KeyFile, ClientCAFile: ca.RootFile,
	}).Credentials(peertls.PolicyControllerURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(methods.ServerOptions(0), grpc.Creds(credentials))...)
	policypb.RegisterPolicyServiceServer(server, service)
	target := grpcserver.Serve(t, server)
	peer := func(uri string) identitycache.Peer {
		svid := ca.Issue(t, uri)
		return identitycache.Peer{
			Target: target,
			TLS: peertls.ClientTLS{
				CAFile: ca.RootFile, ServerURI: peertls.PolicyControllerURI,
				CertFile: svid.CertFile, KeyFile: svid.KeyFile, ClientURI: uri,
			},
		}
	}
	serviceURIs := append(slices.Clone(readers), writers...)
	serviceURIs = append(serviceURIs, managers...)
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
