package serving

import (
	"context"
	"crypto/x509"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/runtimeproxy"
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
// uses the manager's leader-scoped cache or the Controller's observe-only binding watch.
type runtimeProxy struct {
	timing   recordstore.ReportTiming
	security peertls.Security
	server   *runtimeproxy.Server
	cache    cache.Cache
	health   *watchhealth.Health
	// rows answers Sandbox reads, and its change notices enqueue Sandboxes for Runtime discovery.
	rows *recordstore.Store
}

// newRuntimeProxy reads Sandboxes from rows and every other kind from its informers.
func newRuntimeProxy(settings *environmentsconfig.RuntimeProxy, namespace string, apiConfig *rest.Config, scheme *runtime.Scheme, identities auth.IdentityUIDReader, rows *recordstore.Store) (*runtimeProxy, error) {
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
	// KubeVirt informers remain lazy: clusters without its API can serve Pod Sandboxes.
	inventory, err := cache.New(health.Config(apiConfig, watchhealth.KindByPath), cache.Options{
		Scheme: scheme, DefaultNamespaces: map[string]cache.Config{namespace: {}},
		DefaultWatchErrorHandler: func(ctx context.Context, r *toolscache.Reflector, err error) {
			health.WatchErrorHandler(kindByType[r.TypeDescription()])(ctx, r, err)
		},
	})
	if err != nil {
		return nil, err
	}
	// No bearer accounts or workload SVID resolver are installed on the proxy's methods.
	// Only the four exact service allowlists confer authority; delegation stays absent.
	server, err := runtimeproxy.New(runtimeproxy.Config{
		Namespace: namespace, RunnerSecurity: security, AssignmentCanaryUIDs: settings.GetAssignmentCanaryUids(),
		RuntimeReaders: settings.GetReaders(), SessionServices: settings.GetSessionCallers(),
		ControllerServices: settings.GetControllerCallers(), ExecutorServices: settings.GetExecutorCallers(),
	}, recordstore.Reader{Store: rows, Objects: inventory}, rows, health, identities)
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
	return &runtimeProxy{timing: reportTiming(settings), security: security, server: server, cache: inventory, health: health, rows: rows}, nil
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

func (p *runtimeProxy) run(ctx context.Context, address string) error {
	workers, ctx := errgroup.WithContext(ctx)
	workers.Go(func() error { return p.cache.Start(ctx) })
	workers.Go(func() error { return p.server.FollowSandboxRows(ctx, p.rows) })
	workers.Go(func() error {
		if !p.cache.WaitForCacheSync(ctx) {
			return fmt.Errorf("Runtime proxy inventory did not synchronize: %w", ctx.Err())
		}
		p.health.MarkSynced()
		go p.shadow(ctx, address)
		return p.server.RunRuntimeObservers(ctx)
	})
	defer p.health.MarkDraining()
	return workers.Wait()
}
