// Package policyservice serves the real Policy Controller RPC implementation over a test API server.
package policyservice

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubefault"
	"google.golang.org/grpc"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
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

// ServeObjects is Serve for tests that already own a controller-runtime client, including the
// fake client. It still runs the production PolicyService implementation and its informers. clientURI may read and
// write. Identities live in Kubernetes (`identity_store: kubernetes`).
func ServeObjects(t *testing.T, objects client.WithWatch, namespace, clientURI string) identitycache.Peer {
	t.Helper()
	peer, _ := serve(t, objects, namespace, nil, clientURI, "")
	return peer
}

// ServeDatabase is ServeObjects with the Identity record in records (`identity_store: database`), which must be
// listening. PolicyBindings and PolicySets still come from objects. declarerURI may call only DeclareIdentity and
// WithdrawDeclaredIdentity; the second peer is its.
func ServeDatabase(t *testing.T, objects client.WithWatch, namespace, clientURI, declarerURI string, records *identitystore.Store) (identitycache.Peer, identitycache.Peer) {
	t.Helper()
	return serve(t, objects, namespace, records, clientURI, declarerURI)
}

func serve(t *testing.T, objects client.WithWatch, namespace string, records *identitystore.Store, clientURI, declarerURI string) (identitycache.Peer, identitycache.Peer) {
	t.Helper()
	var declarers []string
	if declarerURI != "" {
		declarers = []string{declarerURI}
	}
	service, err := policyrpc.New(namespace, nil, objects, []string{clientURI}, []string{clientURI}, declarers, nil, records)
	if err != nil {
		t.Fatal(err)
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
	ca := peertesting.NewCA(t)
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
	peerOf := func(uri string) identitycache.Peer {
		svid := ca.Issue(t, uri)
		return identitycache.Peer{
			Target: target,
			TLS: peertls.ClientTLS{
				CAFile: ca.RootFile, ServerURI: peertls.PolicyControllerURI,
				CertFile: svid.CertFile, KeyFile: svid.KeyFile, ClientURI: uri,
			},
		}
	}
	if declarerURI == "" {
		return peerOf(clientURI), identitycache.Peer{}
	}
	return peerOf(clientURI), peerOf(declarerURI)
}

// PassPolicyResources wraps fault-injecting funcs so reads of the resources PolicyService serves (Identities,
// PolicyBindings, PolicySets) reach the wrapped client untouched. Hand the result to kubefault.New for a client
// that ServeObjects can serve: the injected faults keep hitting every other kind's reads and watches, and the
// production PolicyService still sees its resources.
func PassPolicyResources(funcs kubefault.Hooks) kubefault.Hooks {
	if get := funcs.Get; get != nil {
		funcs.Get = func(ctx context.Context, source client.WithWatch, key client.ObjectKey, object client.Object, options ...client.GetOption) error {
			switch object.(type) {
			case *policyapi.Identity, *policyapi.PolicyBinding, *policyapi.PolicySet:
				return source.Get(ctx, key, object, options...)
			}
			return get(ctx, source, key, object, options...)
		}
	}
	if list := funcs.List; list != nil {
		funcs.List = func(ctx context.Context, source client.WithWatch, objects client.ObjectList, options ...client.ListOption) error {
			if servedByPolicyService(objects) {
				return source.List(ctx, objects, options...)
			}
			return list(ctx, source, objects, options...)
		}
	}
	if watcher := funcs.Watch; watcher != nil {
		funcs.Watch = func(ctx context.Context, source client.WithWatch, objects client.ObjectList, options ...client.ListOption) (watch.Interface, error) {
			if servedByPolicyService(objects) {
				return source.Watch(ctx, objects, options...)
			}
			return watcher(ctx, source, objects, options...)
		}
	}
	return funcs
}

func servedByPolicyService(objects client.ObjectList) bool {
	switch objects.(type) {
	case *policyapi.IdentityList, *policyapi.PolicyBindingList, *policyapi.PolicySetList:
		return true
	}
	return false
}
