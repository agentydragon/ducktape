// Command egress-proxy is the central egress proxy: it authenticates sandbox workloads, enforces the
// egress policy the cluster holds, substitutes credentials, and records every decision.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/admin"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/history"
	historymigrations "github.com/agentydragon/ducktape/agentplane/egress/internal/history/migrations"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/informer"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/proxy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/upstream"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/kubeclient"
	llmingress "github.com/agentydragon/ducktape/agentplane/llm_ingress/embed"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"k8s.io/client-go/rest"
)

const (
	// drainTimeout bounds how long admitted requests may finish after a termination signal, inside
	// the Pod's termination grace.
	drainTimeout = 20 * time.Second
	// decisionFlushTimeout bounds how long shutdown waits for queued decisions to be written.
	decisionFlushTimeout = 5 * time.Second
	// changesHeartbeat is how often an idle decision change stream proves it is alive.
	changesHeartbeat = 15 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if handled, err := migrate.RunOnly(ctx, os.Args[1:], databaseURLEnv, historymigrations.Up); handled {
		if err != nil {
			slog.Error("Egress migration failed", "error", err)
			os.Exit(1)
		}
		return
	}
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "egress-proxy:", err)
		os.Exit(2)
	}
	level, err := logLevel(c.LogLevels["root"])
	if err != nil {
		fmt.Fprintln(os.Stderr, "egress-proxy:", err)
		os.Exit(2)
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	shutdownTracing, err := observability.Init(ctx, "egress-proxy")
	if err != nil {
		slog.Error("egress-proxy tracing setup failed", "error", err)
		os.Exit(1)
	}
	err = run(ctx, c)
	shutdownTracing()
	if err != nil {
		slog.Error("egress-proxy stopped", "error", err)
		os.Exit(1)
	}
}

// logLevel maps a Python-style level name; the empty name is the default, INFO.
func logLevel(name string) (slog.Level, error) {
	switch name {
	case "", "INFO":
		return slog.LevelInfo, nil
	case "DEBUG":
		return slog.LevelDebug, nil
	case "WARNING":
		return slog.LevelWarn, nil
	case "ERROR":
		return slog.LevelError, nil
	}
	return 0, errors.New("log_levels values must be DEBUG, INFO, WARNING, or ERROR")
}

func kubernetesConfig(kubeconfig string) (*rest.Config, error) {
	base, err := kubeclient.Config(kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("load Kubernetes client configuration: %w", err)
	}
	base.ContentType, base.AcceptContentTypes = "application/json", "application/json"
	// Request admission can read live WorkloadCredentials and Identities; client-go's default of 5
	// requests per second (burst 10) would queue those checks client-side. API Priority and Fairness
	// bounds the load on the server.
	base.QPS = -1
	return base, nil
}

// tokenFile reads a kubelet-rotated token file each time it is called.
func tokenFile(path string) func() (string, error) {
	return func() (string, error) {
		token, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("local_api_server.token_file: %w", err)
		}
		return strings.TrimSpace(string(token)), nil
	}
}

// upstreamRoots is the bundle destinations are verified against: the file when given, else the
// system roots.
func upstreamRoots(path string) (*x509.CertPool, error) {
	if path == "" {
		return x509.SystemCertPool()
	}
	bundle, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("upstream_ca_file: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(bundle) {
		return nil, errors.New("upstream_ca_file holds no certificate")
	}
	return roots, nil
}

func openListener(name, address string) (net.Listener, error) {
	listener, err := netlistener.Open(address)
	if err != nil {
		return nil, fmt.Errorf("%s listener: %w", name, err)
	}
	slog.Info("listening", "listener", name, "address", listener.Addr().String())
	return listener, nil
}

// serving treats a server shut down on purpose as done and anything else as the failure it is.
func serving(name string, err error) error {
	if err == nil || errors.Is(err, http.ErrServerClosed) || errors.Is(err, grpc.ErrServerStopped) {
		return nil
	}
	return fmt.Errorf("%s listener: %w", name, err)
}

func run(ctx context.Context, c config) error {
	inference, err := llmingress.LoadIfConfigured()
	if err != nil {
		return fmt.Errorf("load optional LLM ingress settings: %w", err)
	}
	if !c.EgressEnabled {
		if inference == nil {
			return errors.New("inference-only mode requires AGENTPLANE_LLM_INGRESS_CONFIG_FILE")
		}
		return serveInferenceOnly(ctx, inference)
	}
	if err := migrate.Run(ctx, c.DatabaseURL, historymigrations.Up); err != nil {
		return err
	}
	proxyListener, err := openListener("proxy", c.Forward.ListenAddress)
	if err != nil {
		return err
	}
	defer proxyListener.Close()
	proxyTLS, err := c.Forward.TLSConfig(peertls.EgressProxyURI)
	if err != nil {
		return fmt.Errorf("proxy listener TLS configuration: %w", err)
	}
	if proxyTLS != nil {
		proxyListener = tls.NewListener(proxyListener, proxyTLS)
	}
	adminListener, err := openListener("admin", c.AdminListenAddress)
	if err != nil {
		return err
	}
	defer adminListener.Close()
	return serve(ctx, c, proxyListener, adminListener, inference)
}

func serveInferenceOnly(ctx context.Context, inference *llmingress.Service) error {
	base, err := kubernetesConfig(inference.Kubeconfig())
	if err != nil {
		return err
	}
	identities, stopIdentities, err := identitycache.Start(ctx, inference.PolicyService(), identitycache.StandardGrace)
	if err != nil {
		return fmt.Errorf("start PolicyService Identity view: %w", err)
	}
	defer stopIdentities()
	listener, err := net.Listen("tcp", inference.ListenAddress())
	if err != nil {
		return fmt.Errorf("inference listener: %w", err)
	}
	defer listener.Close()
	server, grpcServer, closeIdle, err := inference.NewHTTPServer(base, identities, nil)
	if err != nil {
		return err
	}
	if err := inference.GateIdentityReadiness(ctx, identities.WaitCurrent); err != nil {
		shutdownContext, cancel := context.WithTimeout(context.Background(), drainTimeout)
		defer cancel()
		_ = inference.Shutdown(shutdownContext, server, grpcServer)
		closeIdle()
		return err
	}
	defer closeIdle()
	stopped := make(chan error, 1)
	go func() { stopped <- server.ServeTLS(listener, "", "") }()
	slog.Info("serving authenticated inference and model configuration", "address", listener.Addr().String())
	shutdown := func() error {
		shutdownContext, cancel := context.WithTimeout(context.Background(), drainTimeout)
		defer cancel()
		return inference.Shutdown(shutdownContext, server, grpcServer)
	}
	select {
	case err := <-stopped:
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		return errors.Join(err, shutdown())
	case <-ctx.Done():
		if err := shutdown(); err != nil {
			return err
		}
		err := <-stopped
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func serve(ctx context.Context, c config, proxyListener, adminListener net.Listener, inference *llmingress.Service) error {
	base, err := kubernetesConfig(c.Kubeconfig)
	if err != nil {
		return err
	}

	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, c.PolicyService, identitycache.StandardGrace)
	if err != nil {
		return fmt.Errorf("start PolicyService Identity view: %w", err)
	}
	defer stopIdentities()
	var inferenceListener net.Listener
	var inferenceServer *http.Server
	var inferenceGRPCServer *grpc.Server
	var closeInferenceTransport func()
	inferenceServed := false
	defer func() {
		if inferenceServer != nil && !inferenceServed {
			shutdownContext, cancel := context.WithTimeout(context.Background(), drainTimeout)
			defer cancel()
			_ = inference.Shutdown(shutdownContext, inferenceServer, inferenceGRPCServer)
		}
	}()
	if inference != nil {
		inferenceListener, err = net.Listen("tcp", inference.ListenAddress())
		if err != nil {
			return fmt.Errorf("inference listener: %w", err)
		}
		defer inferenceListener.Close()
		inferenceServer, inferenceGRPCServer, closeInferenceTransport, err = inference.NewHTTPServer(base, identities, nil)
		if err != nil {
			return err
		}
		defer closeInferenceTransport()
		if err := inference.GateIdentityReadiness(ctx, identities.WaitCurrent); err != nil {
			return err
		}
	}
	records, err := resolver.NewKubernetes(base, c.AllowedServiceAccountNamespaces, identities)
	if err != nil {
		return fmt.Errorf("create live WorkloadCredential resolver: %w", err)
	}
	ca, err := tls.LoadX509KeyPair(c.CACert, c.CAKey)
	if err != nil {
		return fmt.Errorf("interception CA: %w", err)
	}
	roots, err := upstreamRoots(c.UpstreamCAFile)
	if err != nil {
		return err
	}

	index := policy.NewIndex()
	if server := c.LocalAPIServer; server != nil {
		index.LocalAPIServer = &policy.APIServer{Host: server.Host, Port: server.Port, Token: tokenFile(server.TokenFile)}
	}
	watcher, err := informer.New(base, informer.Config{
		Index: index, RulesNamespace: c.RulesNamespace, CredentialsNamespace: c.CredentialsNamespace,
		Identities: identities, PolicyService: policyClient,
	})
	if err != nil {
		return err
	}

	db, err := history.Open(c.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	store, err := history.NewStore(db, time.Duration(c.DecisionRetentionDays)*24*time.Hour, c.DecisionHistorySize)
	if err != nil {
		return err
	}
	decisions, err := history.NewLog(store, history.LogConfig{
		QueueSize: c.DecisionQueueSize, BatchSize: c.DecisionBatchSize, FlushTimeout: decisionFlushTimeout,
	})
	if err != nil {
		return err
	}
	defer decisions.Close()
	changes, err := history.NewChanges(c.DatabaseURL, changesHeartbeat)
	if err != nil {
		return err
	}

	authentication, err := identity.NewAuthenticator(c.Forward, records)
	if err != nil {
		return err
	}
	egress, err := proxy.New(proxy.Options{
		CA: ca, UpstreamRoots: roots, Authentication: authentication, Policy: index,
		Upstream: upstream.NewResolver(c.ExemptNetworks), RecordDenial: decisions.RecordDenial, CommitAdmission: decisions.CommitAdmission,
		TLSPassthroughTargets: c.TLSPassthroughTargets,
		IdleTimeout:           time.Duration(c.IdleTimeoutSeconds) * time.Second,
		ReadHeaderTimeout:     time.Duration(c.ReadHeaderTimeoutSeconds) * time.Second,
	})
	if err != nil {
		return err
	}
	adminServer, err := newAdminServer(c, admin.ServiceOptions{
		Decisions: store, Changes: changes, HistoryHealth: decisions, Index: index.Health, Credentials: index,
	}, authentication, index)
	if err != nil {
		return err
	}

	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() error { watcher.Run(ctx); return nil })
	group.Go(func() error { decisions.RunWriteProbes(ctx, store.ProbeWrite); return nil })
	group.Go(func() error { return serving("proxy", egress.Serve(proxyListener)) })
	// The admin listener is the readiness probe and readiness gates every Service this Pod backs, so
	// it starts accepting last: the readiness check answering means the listeners above are serving.
	group.Go(func() error { return serving("admin", adminServer.Serve(adminListener)) })
	if inferenceServer != nil {
		group.Go(func() error { return serving("inference", inferenceServer.ServeTLS(inferenceListener, "", "")) })
	}
	group.Go(func() error {
		<-ctx.Done()
		return drain(egress, index, adminServer, inference, inferenceServer, inferenceGRPCServer)
	})
	err = group.Wait()
	inferenceServed = true
	return err
}

// drain marks the proxy unready, lets admitted requests finish, then stops the other listeners. The
// admin listener outlives the proxy's drain so the kubelet can see the Pod go unready.
func drain(
	egress *proxy.Proxy,
	index *policy.Index,
	adminServer *adminServer,
	inference *llmingress.Service,
	inferenceServer *http.Server,
	inferenceGRPCServer *grpc.Server,
) error {
	slog.Info("draining")
	index.Health.MarkDraining()
	ctx, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	egressDrained := make(chan error, 1)
	go func() { egressDrained <- egress.Drain(ctx) }()
	var inferenceErr error
	if inferenceServer != nil {
		inferenceErr = inference.Shutdown(ctx, inferenceServer, inferenceGRPCServer)
	}
	if err := <-egressDrained; err != nil {
		slog.Warn("drain deadline reached; closing remaining connections", "error", err)
	}
	err := adminServer.Shutdown(ctx)
	return errors.Join(inferenceErr, err)
}
