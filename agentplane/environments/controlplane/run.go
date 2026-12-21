// Package controlplane runs Environment management and Kubernetes reconciliation.
package controlplane

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/http"
	"time"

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
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
)

// Run serves until ctx is canceled or the manager fails. The caller owns signals and telemetry.
func (c Config) Run(ctx context.Context) error {
	return c.run(ctx, "environments")
}

// SharesDatabase distinguishes the published Sessions store from standalone
// controller fixtures, which supply a separate Environment connection.
func (c Config) SharesDatabase(sessions string) bool {
	return c.databaseURL == sessions
}

// RunEmbedded requires a published schema when using the Sessions database.
func (c Config) RunEmbedded(ctx context.Context, db *sql.DB, sessions string) error {
	if c.SharesDatabase(sessions) {
		raw, err := recordstore.PublishedURL(ctx, db, sessions)
		if err != nil {
			return err
		}
		if raw == "" {
			return fmt.Errorf("Environment records not published")
		}
		c.databaseURL = raw
	}
	return c.run(ctx, "sessions")
}

func (c Config) connectPolicy(ctx context.Context) (policypb.PolicyServiceClient, *identitycache.Cache, func(), error) {
	peer := identitycache.PeerFromConfig(c.settings.GetPolicyService())
	if c.shared == nil {
		return identitycache.Connect(ctx, peer, identitycache.StandardGrace)
	}
	// Workload resolution, claims and writes still use the controller SVID.
	conn, err := peer.Dial()
	if err != nil {
		return nil, nil, nil, err
	}
	return policypb.NewPolicyServiceClient(conn), c.shared.Identities, func() { _ = conn.Close() }, nil
}

func (c Config) run(ctx context.Context, fleet string) error {
	s := c.settings
	if s.GetEnvironmentService().GetSharedListenerOnly() && c.api == nil {
		return fmt.Errorf("shared_listener_only requires the Control Plane listener")
	}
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
	restConfig, err := ctrl.GetConfig()
	if err != nil {
		return err
	}
	restConfig.WrapTransport = observability.WrapHTTPTransport(restConfig.WrapTransport)
	restConfig.Wrap(func(base http.RoundTripper) http.RoundTripper {
		return sandboxcontroller.CreateTransport{RoundTripper: base}
	})
	options := ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: s.GetMetricsBindAddress()},
		HealthProbeBindAddress: s.GetHealthProbeBindAddress(),
	}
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
	lock := &resourcelock.LeaseLock{
		LeaseMeta: metav1.ObjectMeta{Name: "agentplane-sandbox-controller", Namespace: s.GetNamespace()},
		Client:    clientset.CoordinationV1(), LockConfig: resourcelock.ResourceLockConfig{Identity: fleet + "-" + rand.Text()},
	}
	drain := writerTimeout + 5*time.Second
	options.GracefulShutdownTimeout = &drain
	ownership := s.GetEnvironmentService().GetSandboxOwnershipDuration()
	if ownership == nil {
		options.LeaderElection = true
		options.LeaderElectionResourceLockInterface = lock
	}
	options.Cache = cache.Options{
		DefaultNamespaces: map[string]cache.Config{s.GetNamespace(): {}},
		ByObject:          byObject,
	}
	mgr, err := ctrl.NewManager(restConfig, options)
	if err != nil {
		return err
	}
	policyClient, identities, stopIdentities, err := c.connectPolicy(ctx)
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
	// A reconcile uses the record pool while holding its lock. Separate the
	// admission connections so all workers can always make nested row calls.
	workers := max(1, int(s.GetRecordStore().GetDatabaseMaxConnections())/2)
	locks, err := postgres.Open(ctx, c.databaseURL, workers+1, 0)
	if err != nil {
		return err
	}
	defer locks.Close()
	if err := records.Listen(ctx); err != nil {
		return err
	}
	leases := clientset.CoordinationV1()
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
	if ownership != nil {
		// Ownership is checked against the Sandbox row at admission and by
		// LifecycleAuthority. Claim sync still takes the namespace lock.
		checkLeader = context.Context.Err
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
	reconciler := &sandboxcontroller.Reconciler{
		Kube: sandboxcontroller.NewKubernetesBackend(mgr.GetClient(), mgr.GetAPIReader(), kubeVirt, records), Namespace: s.GetNamespace(),
		WithWriter: (&writerGate{namespace: s.GetNamespace(), locks: locks, leader: checkLeader}).run, Workers: workers, RepairInterval: claims.SyncInterval(),
		CheckLeader: checkLeader, Quiescer: quiescer, States: states, Credentials: credentials, Identities: identities, Claims: claims, Now: time.Now,
		FirecrackerStatus: sandboxcontroller.PodProxyFirecrackerStatusReader{Client: clientset},
		Suspender:         suspender,
		Templates:         records, Rows: records,
	}
	if ownership != nil {
		reconciler.Owner = lock.Identity()
		reconciler.OwnershipDuration = ownership.AsDuration()
	} else if s.GetLifecycleGatewayTarget() != "" {
		// Bridge for old settings: keep election, but make its winner
		// participate in the same ownership protocol as a rolling peer.
		reconciler.Owner = lock.Identity()
		reconciler.OwnershipDuration = 3 * writerTimeout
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
			s.GetEnvironmentService(), s.GetNamespace(), restConfig, scheme, policyClient, identities, claims, credentials, records, c.shared,
		)
		if err != nil {
			return err
		}
		if err := mgr.Add(server); err != nil {
			return err
		}
		if c.api != nil {
			c.api <- server.API()
		}
		ready = server.Check
	}
	if err := mgr.AddReadyzCheck("serving", ready); err != nil {
		return err
	}
	if err := mgr.Start(ctx); err != nil {
		// Shutdown wasn't clean. Let outstanding claims expire.
		return err
	}
	if reconciler.Owner != "" {
		// The manager has stopped admission and drained its workers.
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), drain-writerTimeout)
		defer cancel()
		if err := records.ReleaseController(release, reconciler.Owner); err != nil {
			ctrl.Log.Error(err, "Sandbox claims will expire after shutdown")
		}
	}
	return nil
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
