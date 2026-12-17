// The Sandbox Controller's entry point.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	sandboxcontroller "github.com/agentydragon/ducktape/agentplane/environments/internal/controller"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/runtimecontrol"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/serving"
	"github.com/agentydragon/ducktape/agentplane/environments/workloadtype"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/identityclaims"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctrl.SetLogger(logr.FromSlogHandler(slog.Default().Handler()))
	log := ctrl.Log.WithName("sandbox-controller")
	c, err := loadConfig()
	if err == nil {
		var shutdown func()
		shutdown, err = observability.Init(context.Background(), "sandbox-controller")
		if err == nil {
			err = run(c)
			shutdown()
		}
	}
	if err != nil {
		log.Error(err, "controller failed")
		os.Exit(1)
	}
}

func run(c config) error {
	s := c.settings
	ctx := ctrl.SetupSignalHandler()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}
	if err := sandboxapi.AddToScheme(scheme); err != nil {
		return err
	}
	if err := policyapi.AddToScheme(scheme); err != nil {
		return err
	}
	if err := kubevirtv1.AddToScheme(scheme); err != nil {
		return err
	}
	workloads, err := workloadPolicyFromSettings(s.GetKubernetesWorkloads())
	if err != nil {
		return fmt.Errorf("kubernetes_workloads: %w", err)
	}
	restConfig := ctrl.GetConfigOrDie()
	restConfig.WrapTransport = observability.WrapHTTPTransport(restConfig.WrapTransport)
	kubeVirt := false
	if workloads.Manages(workloadtype.KubeVirtVM) {
		readiness := kubeVirtPrerequisites(restConfig)
		workloads.Readiness = map[workloadtype.Type]workloadtype.Readiness{workloadtype.KubeVirtVM: readiness}
		kubeVirt = readiness.Available
		if !readiness.Available {
			ctrl.Log.WithName("sandbox-controller").Error(fmt.Errorf("%s", readiness.Message), "KubeVirt workload type is unavailable", "reason", readiness.Reason)
		}
	}
	byObject, err := sandboxcontroller.CacheByObject(kubeVirt)
	if err != nil {
		return err
	}
	mgr, err := ctrl.NewManager(restConfig, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: s.GetMetricsBindAddress()},
		HealthProbeBindAddress: s.GetHealthProbeBindAddress(),
		// Replicas take turns: only the Lease holder reconciles.
		LeaderElection:          true,
		LeaderElectionID:        "agentplane-sandbox-controller",
		LeaderElectionNamespace: s.GetNamespace(),
		Cache: cache.Options{
			DefaultNamespaces: map[string]cache.Config{s.GetNamespace(): {}},
			ByObject:          byObject,
		},
	})
	if err != nil {
		return err
	}
	gatewayTLS := peertls.ClientTLSFromConfig(s.GetRunnerGatewayTls())
	quiescer := runtimecontrol.GatewayQuiescer{Target: s.GetRunnerGatewayTarget(), TLS: gatewayTLS}
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return err
	}
	states := sandboxcontroller.NewRuntimeStates(runtimecontrol.RuntimeWatcher{Security: peertls.SecurityFromConfig(s.GetRunnerSecurity())}, time.Now)
	if err := mgr.Add(states); err != nil {
		return err
	}
	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, identitycache.PeerFromConfig(s.GetPolicyService()), identitycache.StandardGrace)
	if err != nil {
		return fmt.Errorf("PolicyService Identity view: %w", err)
	}
	defer stopIdentities()
	credentials, err := requester.NewPolicyService(policyClient)
	if err != nil {
		return err
	}
	claims, err := identityClaimsOwner(s.GetIdentityClaims(), func() (identityclaims.Claims, error) {
		return identityclaims.NewClient(policyClient), nil
	})
	if err != nil {
		return err
	}
	// Migrations finish before the manager starts.
	records, err := recordstore.Open(ctx, c.databaseURL, int(s.GetRecordStore().GetDatabaseMaxConnections()))
	if err != nil {
		return err
	}
	defer records.Close()
	if err := records.Listen(ctx); err != nil {
		return err
	}
	reconciler := &sandboxcontroller.Reconciler{
		Kube: sandboxcontroller.NewKubernetesBackend(mgr.GetClient(), mgr.GetAPIReader(), kubeVirt, workloads), Namespace: s.GetNamespace(),
		Quiescer: quiescer, States: states, Credentials: credentials, Identities: identities, Claims: claims, Now: time.Now,
		FirecrackerStatus: sandboxcontroller.PodProxyFirecrackerStatusReader{Client: clientset},
		Suspender:         runtimecontrol.GatewaySuspender{Target: s.GetRunnerGatewayTarget(), TLS: gatewayTLS},
		Templates:         records, Rows: records,
	}
	if err := reconciler.SetupWithManager(mgr); err != nil {
		return err
	}
	if err := mgr.AddHealthzCheck("ping", healthz.Ping); err != nil {
		return err
	}
	ready := healthz.Ping
	if s.EnvironmentService != nil {
		server, err := serving.New(
			s.GetEnvironmentService(), s.GetNamespace(), restConfig, scheme, policyClient, identities, claims, credentials, records, workloads,
		)
		if err != nil {
			return err
		}
		if err := mgr.Add(server); err != nil {
			return err
		}
		ready = server.Check
	}
	if err := mgr.AddReadyzCheck("serving", ready); err != nil {
		return err
	}
	return mgr.Start(ctx)
}

// kubeVirtPrerequisites checks the API resources required to recover VM assignments. It does not enable placement.
func kubeVirtPrerequisites(config *rest.Config) workloadtype.Readiness {
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(config)
	if err != nil {
		return workloadtype.Readiness{Reason: "KubeVirtDiscoveryFailed", Message: fmt.Sprintf("cannot discover KubeVirt APIs: %v", err)}
	}
	resources, err := discoveryClient.ServerResourcesForGroupVersion(kubevirtv1.GroupVersion.String())
	if apierrors.IsNotFound(err) {
		return workloadtype.Readiness{Reason: "KubeVirtMissing", Message: "KubeVirt VM and VMI APIs are not served"}
	}
	if err != nil {
		return workloadtype.Readiness{Reason: "KubeVirtDiscoveryFailed", Message: fmt.Sprintf("cannot discover KubeVirt APIs: %v", err)}
	}
	if !hasKubeVirtWorkloadResources(resources) {
		return workloadtype.Readiness{Reason: "KubeVirtResourcesMissing", Message: "KubeVirt must serve both virtualmachines and virtualmachineinstances"}
	}
	return workloadtype.Readiness{Available: true}
}

func hasKubeVirtWorkloadResources(resources *metav1.APIResourceList) bool {
	if resources == nil {
		return false
	}
	have := map[string]bool{}
	for _, resource := range resources.APIResources {
		have[resource.Name] = true
	}
	return have["virtualmachines"] && have["virtualmachineinstances"]
}
