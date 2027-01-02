package serving

import (
	"context"
	"crypto/x509"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeproxy"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	toolscache "k8s.io/client-go/tools/cache"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// runtimeProxy owns a replica-local inventory and callable Runtime connections. It never
// uses the manager's reconciliation cache or the Controller's observe-only binding watch.
type runtimeProxy struct {
	server *runtimeproxy.Server
	cache  cache.Cache
	health *watchhealth.Health
	// rows answers Environment reads, and its change notices enqueue Environments for Runtime discovery.
	rows *recordstore.Store
}

// newRuntimeProxy reads Environments from rows and every other kind from its informers.
func newRuntimeProxy(settings *environmentsconfig.RuntimeProxy, namespace string, apiConfig *rest.Config, scheme *runtime.Scheme, identities auth.IdentityUIDReader, svids *auth.SVIDResolver, rows *recordstore.Store) (*runtimeProxy, error) {
	security := peertls.SecurityFromConfig(settings.GetRunnerSecurity())
	if err := validateRuntimeProxyCredentials(security); err != nil {
		return nil, err
	}
	health := watchhealth.New()
	kindByType := make(map[string]watchhealth.Kind)
	for kind, object := range map[watchhealth.Kind]client.Object{
		"pods":                    &corev1.Pod{},
		"virtualmachineinstances": &kubevirtv1.VirtualMachineInstance{}, "virtualmachines": &kubevirtv1.VirtualMachine{},
	} {
		kindByType[fmt.Sprintf("%T", object)] = kind
	}
	// KubeVirt informers remain lazy: clusters without its API can serve Pod Environments.
	inventory, err := cache.New(health.Config(apiConfig, watchhealth.KindByPath), cache.Options{
		Scheme: scheme, DefaultNamespaces: map[string]cache.Config{namespace: {}},
		DefaultWatchErrorHandler: func(ctx context.Context, r *toolscache.Reflector, err error) {
			health.WatchErrorHandler(kindByType[r.TypeDescription()])(ctx, r, err)
		},
	})
	if err != nil {
		return nil, err
	}
	config := runtimeproxy.Config{
		Namespace: namespace, RunnerSecurity: security,
		RuntimeReaders:     settings.GetReaders(),
		ControllerServices: settings.GetControllerCallers(),
		ControlTiming:      runtimeproxy.ControlTiming{LivenessTimeout: settings.GetLivenessTimeout().AsDuration()},
	}
	if executor := settings.GetIdentityExecutor(); executor != nil {
		config.ExecutorWorkloads = svids
		config.ProcessDelegation = executor.GetProcessDelegation()
		if grant := executor.GetServiceDelegation(); grant != nil {
			delegation := auth.ServiceDelegationFromConfig(grant)
			config.ExecutorDelegation = &delegation
		}
	}
	server, err := runtimeproxy.New(config, inventory, rows, health, identities)
	if err != nil {
		return nil, err
	}
	pods, err := inventory.GetInformer(context.Background(), &corev1.Pod{})
	if err != nil {
		return nil, err
	}
	if _, err := pods.AddEventHandler(server.RuntimeDiscoveryHandler()); err != nil {
		return nil, err
	}
	return &runtimeProxy{server: server, cache: inventory, health: health, rows: rows}, nil
}

// validateRuntimeProxyCredentials requires the dedicated proxy identity for file-backed mTLS.
func validateRuntimeProxyCredentials(security peertls.Security) error {
	if err := security.Validate(); err != nil {
		return fmt.Errorf("runner_security: %w", err)
	}
	if security.Mode != peertls.MutualTLS {
		return nil
	}
	identity, err := security.TLS.LocalIdentity(x509.ExtKeyUsageClientAuth)
	if err != nil {
		return fmt.Errorf("runner_security client identity: %w", err)
	}
	if identity != peertls.RuntimeProxyURI {
		return fmt.Errorf("runner_security client identity must be %q", peertls.RuntimeProxyURI)
	}
	return nil
}

func (p *runtimeProxy) run(ctx context.Context) error {
	workers, ctx := errgroup.WithContext(ctx)
	workers.Go(func() error { return p.cache.Start(ctx) })
	workers.Go(func() error { return p.server.FollowEnvironmentRows(ctx, p.rows) })
	workers.Go(func() error {
		if !p.cache.WaitForCacheSync(ctx) {
			return fmt.Errorf("Runtime proxy inventory did not synchronize: %w", ctx.Err())
		}
		p.health.MarkSynced()
		return p.server.RunRuntimeObservers(ctx)
	})
	defer p.health.MarkDraining()
	return workers.Wait()
}
