// The Sandbox Controller's entry point.
package main

import (
	"context"
	"crypto/rand"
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
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	sandboxcontroller "github.com/agentydragon/ducktape/agentplane/environments/internal/controller"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/runtimecontrol"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/serving"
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
	restConfig := ctrl.GetConfigOrDie()
	restConfig.WrapTransport = observability.WrapHTTPTransport(restConfig.WrapTransport)
	kubeVirt, err := servesKubeVirt(restConfig)
	if err != nil {
		return err
	}
	if !kubeVirt {
		ctrl.Log.WithName("sandbox-controller").Info("KubeVirt's API is not served: VM Sandboxes stay unready")
	}
	byObject, err := sandboxcontroller.CacheByObject(kubeVirt)
	if err != nil {
		return err
	}
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return err
	}
	// Use a fresh identity per process, including restarts in the same Pod.
	leases := clientset.CoordinationV1()
	lock := &resourcelock.LeaseLock{
		LeaseMeta: metav1.ObjectMeta{Name: "agentplane-sandbox-controller", Namespace: s.GetNamespace()},
		Client:    leases, LockConfig: resourcelock.ResourceLockConfig{Identity: rand.Text()},
	}
	checkLeader := func(ctx context.Context) error {
		// A separate live GET avoids the manager cache and the lock's mutable last read.
		lease, err := leases.Leases(lock.LeaseMeta.Namespace).Get(ctx, lock.LeaseMeta.Name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		spec := lease.Spec
		if spec.HolderIdentity == nil || *spec.HolderIdentity != lock.Identity() ||
			spec.RenewTime == nil || spec.LeaseDurationSeconds == nil ||
			!time.Now().Before(spec.RenewTime.Add(time.Duration(*spec.LeaseDurationSeconds)*time.Second)) {
			return fmt.Errorf("controller no longer holds the Runtime lifecycle lease")
		}
		return ctx.Err()
	}
	mgr, err := ctrl.NewManager(restConfig, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: s.GetMetricsBindAddress()},
		HealthProbeBindAddress: s.GetHealthProbeBindAddress(),
		// Replicas take turns: only the Lease holder reconciles.
		LeaderElection:                      true,
		LeaderElectionResourceLockInterface: lock,
		Cache: cache.Options{
			DefaultNamespaces: map[string]cache.Config{s.GetNamespace(): {}},
			ByObject:          byObject,
		},
	})
	if err != nil {
		return err
	}
	gatewayTLS := peertls.ClientTLSFromConfig(s.GetRunnerGatewayTls())
	var quiescer sandboxcontroller.Quiescer = runtimecontrol.GatewayQuiescer{Target: s.GetRunnerGatewayTarget(), TLS: gatewayTLS}
	var suspender sandboxcontroller.RuntimeSuspender = runtimecontrol.GatewaySuspender{Target: s.GetRunnerGatewayTarget(), TLS: gatewayTLS}
	watcher := runtimecontrol.RuntimeWatcher{Security: peertls.SecurityFromConfig(s.GetRunnerSecurity())}
	if target := s.GetLifecycleGatewayTarget(); target != "" {
		gateway, err := runtimecontrol.NewLifecycleGateway(target, gatewayTLS, lock.Identity())
		if err != nil {
			return err
		}
		defer gateway.Close()
		quiescer = gateway
		suspender = gateway
		watcher.Gateway = gateway
	}
	states := sandboxcontroller.NewRuntimeStates(watcher, time.Now)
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
		Kube: sandboxcontroller.NewKubernetesBackend(mgr.GetClient(), mgr.GetAPIReader(), kubeVirt), Namespace: s.GetNamespace(),
		CheckLeader: checkLeader, Quiescer: quiescer, States: states, Credentials: credentials, Identities: identities, Claims: claims, Now: time.Now,
		FirecrackerStatus: sandboxcontroller.PodProxyFirecrackerStatusReader{Client: clientset},
		Suspender:         suspender,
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
			s.GetEnvironmentService(), s.GetNamespace(), restConfig, scheme, policyClient, identities, claims, credentials, records,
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

// servesKubeVirt is whether the cluster serves the VirtualMachine API this controller watches.
func servesKubeVirt(config *rest.Config) (bool, error) {
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(config)
	if err != nil {
		return false, err
	}
	_, err = discoveryClient.ServerResourcesForGroupVersion(kubevirtv1.GroupVersion.String())
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}
