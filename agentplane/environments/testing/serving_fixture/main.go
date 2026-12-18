// This fixture runs the production every-replica listener without leader-only reconcilers.
// App tests own their Sandbox status and Runtime process; full manager coverage lives in k3s.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/serving"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/observability"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
)

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The production client configuration (cmd/main.go), read from KUBECONFIG. Its client-side rate limits pace
	// the WatchEnvironments refreshes the Session Dispatcher's inventory follows.
	config, err := ctrl.GetConfig()
	if err != nil {
		return err
	}
	config.WrapTransport = observability.WrapHTTPTransport(config.WrapTransport)
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}
	if err := sandboxapi.AddToScheme(scheme); err != nil {
		return err
	}
	for _, add := range []func(*runtime.Scheme) error{policyapi.AddToScheme, workloadapi.AddToScheme} {
		if err := add(scheme); err != nil {
			return err
		}
	}
	namespace := os.Getenv("ENVIRONMENTS_TEST_NAMESPACE")
	callers := split(os.Getenv("ENVIRONMENTS_TEST_CALLERS"))
	var runtimeProxy *environmentsconfig.RuntimeProxy
	if certFile := os.Getenv("ENVIRONMENTS_TEST_RUNTIME_PROXY_CERT"); certFile != "" {
		runtimeProxy = &environmentsconfig.RuntimeProxy{
			RunnerSecurity: &peertlsconfig.Security{
				Mode: proto.String("mtls"),
				Tls: &peertlsconfig.TLS{
					CertFile: proto.String(certFile),
					KeyFile:  proto.String(os.Getenv("ENVIRONMENTS_TEST_RUNTIME_PROXY_KEY")),
					CaFile:   proto.String(os.Getenv("ENVIRONMENTS_TEST_RUNTIME_PROXY_CA")),
				},
			},
			Readers:           split(os.Getenv("ENVIRONMENTS_TEST_RUNTIME_READERS")),
			ControllerCallers: split(os.Getenv("ENVIRONMENTS_TEST_RUNTIME_CONTROLLER_CALLERS")),
		}
	}
	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, identitycache.Peer{
		Target: os.Getenv("ENVIRONMENTS_TEST_POLICY_TARGET"),
		TLS: peertls.ClientTLS{
			CAFile: os.Getenv("ENVIRONMENTS_TEST_POLICY_CA"), ServerURI: peertls.PolicyControllerURI,
			CertFile: os.Getenv("ENVIRONMENTS_TEST_POLICY_CERT"), KeyFile: os.Getenv("ENVIRONMENTS_TEST_POLICY_KEY"),
			ClientURI: peertls.SandboxControllerURI,
		},
	}, identitycache.StandardGrace)
	if err != nil {
		return err
	}
	defer stopIdentities()
	// Sandboxes and templates live in the record store, as in deployment.
	records, err := recordstore.Open(ctx, os.Getenv("ENVIRONMENTS_TEST_DATABASE_URL"), 2)
	if err != nil {
		return err
	}
	defer records.Close()
	if err := records.Listen(ctx); err != nil {
		return err
	}
	// Sandbox registrations live in PolicyService, as in deployment.
	registrations, err := requester.NewPolicyService(policyClient)
	if err != nil {
		return err
	}
	var delegation *delegationconfig.ServiceDelegation
	if os.Getenv("ENVIRONMENTS_TEST_ACTIONS_DELEGATION") == "1" {
		delegation = &delegationconfig.ServiceDelegation{
			Actors:  []*delegationconfig.ServiceDelegator{{SpiffeId: proto.String(peertls.ActionsURI)}},
			Methods: []string{"/agentplane.environments.v1.EnvironmentService/GetEnvironment"},
		}
	}
	server, err := serving.New(&environmentsconfig.EnvironmentService{
		PolicyNamespace: proto.String(namespace),
		Rpc: &listenerconfig.Listener{
			ListenAddress: proto.String(os.Getenv("ENVIRONMENTS_TEST_LISTEN_ADDRESS")),
			Tls: &listenerconfig.TLS{
				CertFile: proto.String(os.Getenv("ENVIRONMENTS_TEST_CERT")), KeyFile: proto.String(os.Getenv("ENVIRONMENTS_TEST_KEY")),
			},
			Auth: []*listenerconfig.Auth{{Mode: proto.String("spiffe"), CaFile: proto.String(os.Getenv("ENVIRONMENTS_TEST_CA"))}},
		},
		ServiceReaders: split(os.Getenv("ENVIRONMENTS_TEST_READERS")), ServiceManagers: callers, ServiceOperators: callers,
		WakeExecutors:     split(os.Getenv("ENVIRONMENTS_TEST_WAKE_EXECUTORS")),
		RuntimeProxy:      runtimeProxy,
		ServiceDelegation: delegation,
	}, namespace, config, scheme, policyClient, identities, sandboxclaims.Disabled(), registrations, records)
	if err != nil {
		return err
	}
	if runtimeProxy != nil {
		if err := server.AddFixtureGateway(split(os.Getenv("ENVIRONMENTS_TEST_RUNTIME_SESSION_CALLERS")), split(os.Getenv("ENVIRONMENTS_TEST_RUNTIME_EXECUTOR_CALLERS"))); err != nil {
			return err
		}
	}
	return server.Start(ctx)
}

func split(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	var values []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			values = append(values, item)
		}
	}
	return values
}
