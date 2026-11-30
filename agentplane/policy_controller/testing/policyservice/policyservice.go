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
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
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
	scheme := runtime.NewScheme()
	if err := policyapi.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	objects, err := client.NewWithWatch(config, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	return ServeObjects(t, objects, namespace, clientURI)
}

// ServeObjects is Serve for tests that already own a controller-runtime client, including the
// fake client. It still runs the production PolicyService implementation and its informers.
func ServeObjects(t *testing.T, objects client.WithWatch, namespace, clientURI string) identitycache.Peer {
	t.Helper()
	service, err := policyrpc.New(namespace, nil, objects, []string{clientURI}, nil)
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
	clientSVID := ca.Issue(t, clientURI)
	credentials, err := (peertls.ServerTLSListener{
		Listen: ":0", CertFile: serverSVID.CertFile, KeyFile: serverSVID.KeyFile, ClientCAFile: ca.RootFile,
	}).Credentials(peertls.PolicyControllerURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(methods.ServerOptions(0), grpc.Creds(credentials))...)
	policypb.RegisterPolicyServiceServer(server, service)
	return identitycache.Peer{
		Target: grpcserver.Serve(t, server),
		TLS: peertls.ClientTLS{
			CAFile: ca.RootFile, ServerURI: peertls.PolicyControllerURI,
			CertFile: clientSVID.CertFile, KeyFile: clientSVID.KeyFile, ClientURI: clientURI,
		},
	}
}

// ServeClient adapts a static fake client for tests that only need the initial PolicyService
// snapshot. Its watch stream remains open but does not synthesize change events.
func ServeClient(t *testing.T, objects client.Client, namespace, clientURI string) identitycache.Peer {
	t.Helper()
	return ServeObjects(t, staticWatchClient{Client: objects}, namespace, clientURI)
}

type staticWatchClient struct{ client.Client }

func (staticWatchClient) Watch(context.Context, client.ObjectList, ...client.ListOption) (watch.Interface, error) {
	return watch.NewRaceFreeFake(), nil
}
