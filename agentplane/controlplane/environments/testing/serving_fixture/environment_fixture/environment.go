// Run EnvironmentService on its production handlers, optionally with the Environment reconciler on envtest.
package environmentfixture

import (
	"context"
	"crypto/rand"
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/controller"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecontrol"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/serving"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
)

func Run(ctx context.Context, ready chan<- serving.API) error {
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
			LivenessTimeout: &durationpb.Duration{Seconds: 30},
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
		if os.Getenv("ENVIRONMENTS_TEST_SAMPLER_EXECUTOR") == "1" {
			runtimeProxy.IdentityExecutor = &environmentsconfig.RuntimeProxy_IdentityExecutor{
				ServiceDelegation: &delegationconfig.ServiceDelegation{
					Actors: []*delegationconfig.ServiceDelegator{{SpiffeId: proto.String(peertls.CentralSamplerURI)}},
					Methods: []string{
						executorpb.Executor_OpenSession_FullMethodName,
						executorpb.Executor_StartProcess_FullMethodName,
						executorpb.Executor_ReadProcess_FullMethodName,
						executorpb.Executor_WriteProcess_FullMethodName,
						executorpb.Executor_SignalProcess_FullMethodName,
						executorpb.Executor_TerminateProcess_FullMethodName,
						executorpb.Executor_GetFileMetadata_FullMethodName,
						executorpb.Executor_OpenFile_FullMethodName,
						executorpb.Executor_ReadFile_FullMethodName,
						executorpb.Executor_CloseFile_FullMethodName,
					},
				},
			}
		}
	}
	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, identitycache.Peer{
		Target: os.Getenv("ENVIRONMENTS_TEST_POLICY_TARGET"),
		TLS: peertls.ClientTLS{
			CAFile: os.Getenv("ENVIRONMENTS_TEST_POLICY_CA"), ServerURI: peertls.PolicyControllerURI,
			CertFile: os.Getenv("ENVIRONMENTS_TEST_POLICY_CERT"), KeyFile: os.Getenv("ENVIRONMENTS_TEST_POLICY_KEY"),
			ClientURI: peertls.EnvironmentControllerURI,
		},
	}, identitycache.StandardGrace)
	if err != nil {
		return err
	}
	defer stopIdentities()
	// Environments live in the record store, as in deployment.
	records, err := recordstore.Open(ctx, os.Getenv("ENVIRONMENTS_TEST_DATABASE_URL"), 2)
	if err != nil {
		return err
	}
	defer records.Close()
	if err := records.Listen(ctx); err != nil {
		return err
	}
	// Environment registrations live in PolicyService, as in deployment.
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
		EnvironmentOwnershipDuration: &durationpb.Duration{Seconds: 120},
		EnvironmentWriterTimeout:     &durationpb.Duration{Seconds: 45},
		MinimumIdleSuspendAfter:      &durationpb.Duration{Seconds: 60},
		PolicyNamespace:              proto.String(namespace),
		ServiceCallerMethods:         fixtureCallerMethods(callers),
		ServiceOperators:             callers,
		RuntimeProxy:                 runtimeProxy,
		ServiceDelegation:            delegation,
	}
	reconcile := os.Getenv("ENVIRONMENTS_TEST_RECONCILE") == "1"
	server, err := serving.New(settings, namespace, config, scheme, policyClient, identities, environmentclaims.Disabled(), registrations, records, nil, "", nil)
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
	byObject, err := controller.CacheByObject(false)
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
	states := controller.NewRuntimeStates(nil, time.Now)
	var gateway *runtimecontrol.LifecycleGateway
	if target := os.Getenv("ENVIRONMENTS_TEST_LIFECYCLE_GATEWAY"); target != "" {
		tls := peertls.Config{
			CAFile: os.Getenv("ENVIRONMENTS_TEST_CA"), CertFile: os.Getenv("ENVIRONMENTS_TEST_CERT"), KeyFile: os.Getenv("ENVIRONMENTS_TEST_KEY"),
		}
		gateway, err = runtimecontrol.NewLifecycleGateway(target, &peertls.ClientTLS{
			ServerURI: peertls.RuntimeProxyURI, ClientURI: peertls.EnvironmentControllerURI,
			CAFile: tls.CAFile, CertFile: tls.CertFile, KeyFile: tls.KeyFile,
		}, owner, 30*time.Second)
		if err != nil {
			return err
		}
		defer gateway.Close()
		states = controller.NewRuntimeStates(runtimecontrol.RuntimeWatcher{
			HeartbeatTimeout: 30 * time.Second,
			Gateway:          gateway, Security: peertls.Security{Mode: peertls.MutualTLS, TLS: &tls},
		}, time.Now)
		if err := mgr.Add(states); err != nil {
			return err
		}
	}
	r := &controller.Reconciler{
		Kube:      controller.NewKubernetesBackend(mgr.GetClient(), mgr.GetAPIReader(), false, records),
		Namespace: namespace, Rows: records, PodSetup: "test-pod-setup", Now: time.Now,
		Ownership: controller.Ownership{Holder: owner, Duration: settings.GetEnvironmentOwnershipDuration().AsDuration()},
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

// hostAPI serves api as the Sessions listener does, with the fixture's Environment Controller SVID, for callers that need
// no Session Dispatcher. The Dispatcher's readiness gate opens at once.
func hostAPI(api serving.API) (*grpc.Server, error) {
	files := peertls.Config{
		CertFile: os.Getenv("ENVIRONMENTS_TEST_CERT"), KeyFile: os.Getenv("ENVIRONMENTS_TEST_KEY"), CAFile: os.Getenv("ENVIRONMENTS_TEST_CA"),
	}
	tlsConfig, err := files.WorkloadServerTLSConfigWithServices(peertls.EnvironmentControllerURI, true)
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
	states *controller.RuntimeStates
}

func (q observedQuiescer) Quiesce(_ context.Context, environment *environmentapi.Environment, _ *time.Time) (controller.QuiesceResult, error) {
	a := environment.Status.RuntimeAssignment
	if a == nil {
		return controller.QuiesceResult{}, nil
	}
	snapshot := q.states.Snapshot(environment, a.IncarnationUID)
	stage := snapshot.Facts.Stage
	return controller.QuiesceResult{
		Quiescing: snapshot.Connected && (stage == controller.QuiesceDraining || stage == controller.QuiesceFlushing),
	}, nil
}

func fixtureCallerMethods(callers []string) *environmentsconfig.ServiceCallerMethods {
	grants := map[string]*environmentsconfig.ServiceCallerMethods_Grant{}
	add := func(callers []string, methods ...string) {
		for _, caller := range callers {
			if grants[caller] == nil {
				grants[caller] = &environmentsconfig.ServiceCallerMethods_Grant{}
			}
			grants[caller].Methods = append(grants[caller].Methods, methods...)
		}
	}
	add(split(os.Getenv("ENVIRONMENTS_TEST_READERS")),
		environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
		environmentpb.EnvironmentService_GetEnvironmentByName_FullMethodName,
		environmentpb.EnvironmentService_WatchEnvironments_FullMethodName,
		environmentpb.EnvironmentService_WatchEnvironment_FullMethodName,
		environmentpb.EnvironmentService_GetEnvironmentIdentityRecord_FullMethodName,
		environmentpb.EnvironmentService_WatchEnvironmentIdentityRecord_FullMethodName,
		environmentpb.EnvironmentService_GetRuntimeDiagnostics_FullMethodName,
	)
	add(callers,
		environmentpb.EnvironmentService_CreateEnvironment_FullMethodName,
		environmentpb.EnvironmentService_DeleteEnvironment_FullMethodName,
		environmentpb.EnvironmentService_SetEnvironmentIdentity_FullMethodName,
		environmentpb.EnvironmentService_SetEnvironmentIdleSuspend_FullMethodName,
		environmentpb.EnvironmentService_SetEnvironmentWakeOnSend_FullMethodName,
		environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName,
		environmentpb.EnvironmentService_SuspendEnvironment_FullMethodName,
		environmentpb.EnvironmentService_CreateStoragePool_FullMethodName,
		environmentpb.EnvironmentService_GetStoragePool_FullMethodName,
		environmentpb.EnvironmentService_ListStoragePools_FullMethodName,
		environmentpb.EnvironmentService_UpdateStoragePool_FullMethodName,
		environmentpb.EnvironmentService_DeleteStoragePool_FullMethodName,
		environmentpb.EnvironmentService_CreateVolume_FullMethodName,
		environmentpb.EnvironmentService_GetVolume_FullMethodName,
		environmentpb.EnvironmentService_ListVolumes_FullMethodName,
		environmentpb.EnvironmentService_DeleteVolume_FullMethodName,
		environmentpb.EnvironmentService_WatchVolumes_FullMethodName,
	)
	add(split(os.Getenv("ENVIRONMENTS_TEST_WAKE_EXECUTORS")), environmentpb.EnvironmentService_WakeEnvironment_FullMethodName)
	add([]string{peertls.RuntimeProxyURI}, environmentpb.EnvironmentService_WatchRuntimeAssignments_FullMethodName)
	add([]string{peertls.AppURI},
		environmentpb.EnvironmentService_WatchRuntimeAssignments_FullMethodName,
		environmentpb.EnvironmentService_WatchRuntimeDiagnostics_FullMethodName,
		environmentpb.EnvironmentService_WatchEnvironmentResources_FullMethodName,
		environmentpb.EnvironmentService_WatchEnvironmentResourceSummaries_FullMethodName,
	)
	return &environmentsconfig.ServiceCallerMethods{Callers: grants}
}
