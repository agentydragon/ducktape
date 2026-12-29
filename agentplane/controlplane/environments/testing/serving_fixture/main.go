// Run EnvironmentService on its production handlers, optionally with the Sandbox reconciler on envtest.
package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	sandboxcontroller "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/controller"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agentydragon/ducktape/agentplane/controlplane"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecontrol"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/serving"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/component"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/migrations"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/servicecmd"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
)

func main() {
	if os.Getenv(component.DatabaseURLEnv) != "" {
		servicecmd.Command[component.Config]{
			Name: "Control plane fixture", TelemetryName: "control-plane-fixture",
			DatabaseURLEnv: component.DatabaseURLEnv, Up: migrations.Up,
			Load: component.LoadConfig, Run: func(ctx context.Context, c component.Config) error {
				return controlplane.Serve(ctx, c, run)
			},
		}.Main()
		return
	}
	// Some callers only need an inventory peer, with no Session clients.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, nil, nil, nil); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(ctx context.Context, _ *sql.DB, _ *component.Policy, ready chan<- serving.API) error {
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
	namespace := os.Getenv("ENVIRONMENTS_TEST_NAMESPACE")
	callers := split(os.Getenv("ENVIRONMENTS_TEST_CALLERS"))
	var runtimeProxy *environmentsconfig.RuntimeProxy
	if certFile := os.Getenv("ENVIRONMENTS_TEST_RUNTIME_PROXY_CERT"); certFile != "" {
		runtimeProxy = &environmentsconfig.RuntimeProxy{
			RunnerSecurity: &peertlsconfig.Security{
				Transport: &peertlsconfig.Security_Mtls{Mtls: &peertlsconfig.TLS{
					CertFile: proto.String(certFile),
					KeyFile:  proto.String(os.Getenv("ENVIRONMENTS_TEST_RUNTIME_PROXY_KEY")),
					CaFile:   proto.String(os.Getenv("ENVIRONMENTS_TEST_RUNTIME_PROXY_CA")),
				}},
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
	settings := &environmentsconfig.EnvironmentService{
		SandboxOwnershipDuration: &durationpb.Duration{Seconds: 120},
		SandboxWriterTimeout:     &durationpb.Duration{Seconds: 45},
		MinimumIdleSuspendAfter:  &durationpb.Duration{Seconds: 60},
		AcceptTemplateCreates:    proto.Bool(true),
		PolicyNamespace:          proto.String(namespace),
		ServiceReaders:           split(os.Getenv("ENVIRONMENTS_TEST_READERS")), ServiceManagers: callers, ServiceOperators: callers,
		WakeExecutors:     split(os.Getenv("ENVIRONMENTS_TEST_WAKE_EXECUTORS")),
		RuntimeProxy:      runtimeProxy,
		ServiceDelegation: delegation,
	}
	reconcile := os.Getenv("ENVIRONMENTS_TEST_RECONCILE") == "1"
	if reconcile || (len(callers) == 1 && callers[0] == peertls.SandboxControllerURI) {
		settings.TemplateWriters = callers
	}
	server, err := serving.New(settings, namespace, config, scheme, policyClient, identities, environmentclaims.Disabled(), registrations, records, nil)
	if err != nil {
		return err
	}
	if ready != nil {
		ready <- server.API()
	} else {
		api, err := hostAPI(server.API())
		if err != nil {
			return err
		}
		defer api.Stop()
		listener, err := netlistener.Open(os.Getenv("ENVIRONMENTS_TEST_LISTEN_ADDRESS"))
		if err != nil {
			return err
		}
		go func() {
			if err := api.Serve(listener); err != nil {
				log.Fatalf("EnvironmentService listener: %v", err)
			}
		}()
	}
	if !reconcile {
		return server.Start(ctx)
	}
	byObject, err := sandboxcontroller.CacheByObject(false)
	if err != nil {
		return err
	}
	mgr, err := ctrl.NewManager(config, ctrl.Options{
		Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"},
		Cache: cache.Options{DefaultNamespaces: map[string]cache.Config{namespace: {}}, ByObject: byObject},
	})
	if err != nil {
		return err
	}
	owner := rand.Text()
	states := sandboxcontroller.NewRuntimeStates(nil, time.Now)
	var gateway *runtimecontrol.LifecycleGateway
	if target := os.Getenv("ENVIRONMENTS_TEST_LIFECYCLE_GATEWAY"); target != "" {
		tls := peertls.Config{
			CAFile: os.Getenv("ENVIRONMENTS_TEST_CA"), CertFile: os.Getenv("ENVIRONMENTS_TEST_CERT"), KeyFile: os.Getenv("ENVIRONMENTS_TEST_KEY"),
		}
		gateway, err = runtimecontrol.NewLifecycleGateway(target, &peertls.ClientTLS{
			ServerURI: peertls.RuntimeProxyURI, ClientURI: peertls.SandboxControllerURI,
			CAFile: tls.CAFile, CertFile: tls.CertFile, KeyFile: tls.KeyFile,
		}, owner, 30*time.Second)
		if err != nil {
			return err
		}
		defer gateway.Close()
		states = sandboxcontroller.NewRuntimeStates(runtimecontrol.RuntimeWatcher{
			HeartbeatTimeout: 30 * time.Second,
			Gateway:          gateway, Security: peertls.Security{Mode: peertls.MutualTLS, TLS: &tls},
		}, time.Now)
		if err := mgr.Add(states); err != nil {
			return err
		}
	}
	r := &sandboxcontroller.Reconciler{
		Kube:      sandboxcontroller.NewKubernetesBackend(mgr.GetClient(), mgr.GetAPIReader(), false, records),
		Namespace: namespace, Rows: records, Templates: records, PodSetup: "test-pod-setup", Now: time.Now,
		Ownership: sandboxcontroller.Ownership{Holder: owner, Duration: settings.GetSandboxOwnershipDuration().AsDuration()},
		Claims:    environmentclaims.Disabled(), Identities: identities, Credentials: registrations,
		RepairInterval: 2 * time.Second, States: states, Quiescer: observedQuiescer{states: states},
	}
	// A real Runtime can use the production Quiesce RPC, fenced by the
	// controller's assignment, incarnation and accepted boot ID.
	if os.Getenv("ENVIRONMENTS_TEST_QUIESCE_VIA_GATEWAY") == "1" {
		if gateway == nil {
			return errors.New("controller-driven Quiesce requires a lifecycle gateway")
		}
		r.Quiescer = gateway
	}
	if err := r.SetupWithManager(mgr); err != nil {
		return err
	}
	if err := mgr.Add(server); err != nil {
		return err
	}
	return mgr.Start(ctx)
}

// hostAPI serves api as the Sessions listener does, with the fixture's Sandbox Controller SVID, for callers that need
// no Session Dispatcher. The Dispatcher's readiness gate opens at once.
func hostAPI(api serving.API) (*grpc.Server, error) {
	files := peertls.Config{
		CertFile: os.Getenv("ENVIRONMENTS_TEST_CERT"), KeyFile: os.Getenv("ENVIRONMENTS_TEST_KEY"), CAFile: os.Getenv("ENVIRONMENTS_TEST_CA"),
	}
	tlsConfig, err := files.WorkloadServerTLSConfigWithServices(peertls.SandboxControllerURI, true)
	if err != nil {
		return nil, err
	}
	transport, err := peertls.ServerCredentials(tlsConfig)
	if err != nil {
		return nil, err
	}
	methods := auth.HealthMethods()
	methods[discovery.Method], err = auth.Services([]string{peertls.ActionsURI})
	if err != nil {
		return nil, err
	}
	if err := api.AddMethods(methods); err != nil {
		return nil, err
	}
	server := grpc.NewServer(append(methods.ServerOptions(0), api.WatchOption(), grpc.Creds(transport))...)
	api.Register(server)
	if err := discovery.Register(server, &environmentpb.EnvironmentService_ServiceDesc); err != nil {
		return nil, err
	}
	health, dispatcherReady := api.SharedHealth()
	healthpb.RegisterHealthServer(server, health)
	dispatcherReady()
	return server, nil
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

// Fixtures without a real Runtime cannot initiate quiescence. If the test
// has already started draining or flushing, wait for that work to finish.
type observedQuiescer struct {
	states *sandboxcontroller.RuntimeStates
}

func (q observedQuiescer) Quiesce(_ context.Context, sb *environmentapi.Environment, _ *time.Time) (sandboxcontroller.QuiesceResult, error) {
	a := sb.Status.RuntimeAssignment
	if a == nil {
		return sandboxcontroller.QuiesceResult{}, nil
	}
	snapshot := q.states.Snapshot(sb, a.IncarnationUID)
	stage := snapshot.Facts.Stage
	return sandboxcontroller.QuiesceResult{
		Quiescing: snapshot.Connected && (stage == sandboxcontroller.QuiesceDraining || stage == sandboxcontroller.QuiesceFlushing),
	}, nil
}
