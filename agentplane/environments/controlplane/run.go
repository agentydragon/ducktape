// Package controlplane runs Environment management and Kubernetes reconciliation.
package controlplane

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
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
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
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

// Run serves until ctx is canceled or the manager fails. The caller owns signals and telemetry.
func (c Config) Run(ctx context.Context) error {
	return c.run(ctx, "environments")
}

// RunEmbedded follows the one-way publication without restarting Sessions.
// Stop and join the old manager (including LISTEN and streaming RPCs) before
// binding the same endpoints and taking a new controller snapshot.
func (c Config) RunEmbedded(ctx context.Context, sessions string) error {
	db, err := postgres.Open(ctx, sessions, 1, 1)
	if err != nil {
		return err
	}
	defer db.Close()
	raw, err := recordstore.PublishedURL(ctx, db, sessions)
	if err != nil {
		return err
	}
	if raw == "" {
		if sessions == c.databaseURL {
			return fmt.Errorf("Environment records not published")
		}
		old, stop := context.WithCancel(ctx)
		defer stop()
		done := make(chan error, 1)
		previous := c
		go func() { done <- previous.run(old, "sessions") }()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for raw == "" {
			select {
			case err := <-done:
				return err
			case <-ctx.Done():
				stop()
				return <-done
			case <-ticker.C:
				raw, err = recordstore.PublishedURL(ctx, db, sessions)
				if err != nil {
					raw = ""
				}
			}
		}
		stop()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	c.databaseURL = raw
	return c.run(ctx, "sessions")
}

// RunAPI serves management RPCs without competing for the controller Lease.
func (c Config) RunAPI(ctx context.Context) error {
	if c.settings.EnvironmentService == nil {
		return fmt.Errorf("API-only mode requires environment_service")
	}
	return c.run(ctx, "")
}

func (c Config) run(ctx context.Context, fleet string) error {
	reconcile := fleet != ""
	s := c.settings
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
	options := ctrl.Options{
		// Controller names remain registered globally after manager shutdown.
		Controller:             ctrlconfig.Controller{SkipNameValidation: new(fleet == "sessions")},
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: s.GetMetricsBindAddress()},
		HealthProbeBindAddress: s.GetHealthProbeBindAddress(),
	}
	var clientset *kubernetes.Clientset
	var kubeVirt bool
	var lock *resourcelock.LeaseLock
	if reconcile {
		kubeVirt, err = servesKubeVirt(restConfig)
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
		clientset, err = kubernetes.NewForConfig(restConfig)
		if err != nil {
			return err
		}
		// Use a fresh identity per process, including restarts in the same Pod.
		lock = &resourcelock.LeaseLock{
			LeaseMeta: metav1.ObjectMeta{Name: "agentplane-sandbox-controller", Namespace: s.GetNamespace()},
			Client:    clientset.CoordinationV1(), LockConfig: resourcelock.ResourceLockConfig{Identity: fleet + "-" + rand.Text()},
		}
		drain := writerTimeout + 5*time.Second
		options.GracefulShutdownTimeout = &drain
		options.LeaderElection = true
		options.LeaderElectionResourceLockInterface = lock
		options.Cache = cache.Options{
			DefaultNamespaces: map[string]cache.Config{s.GetNamespace(): {}},
			ByObject:          byObject,
		}
	}
	mgr, err := ctrl.NewManager(restConfig, options)
	if err != nil {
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
	if reconcile {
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
			Kube: sandboxcontroller.NewKubernetesBackend(mgr.GetClient(), mgr.GetAPIReader(), kubeVirt), Namespace: s.GetNamespace(),
			WithWriter:  (&writerGate{reader: mgr.GetAPIReader(), writer: mgr.GetClient(), namespace: s.GetNamespace(), identity: lock.Identity(), leader: checkLeader}).run,
			CheckLeader: checkLeader, Quiescer: quiescer, States: states, Credentials: credentials, Identities: identities, Claims: claims, Now: time.Now,
			FirecrackerStatus: sandboxcontroller.PodProxyFirecrackerStatusReader{Client: clientset},
			Suspender:         suspender,
			Templates:         records, Rows: records,
		}
		if err := reconciler.SetupWithManager(mgr); err != nil {
			return err
		}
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
