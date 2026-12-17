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

	"github.com/agentydragon/ducktape/agentplane/egress/egressconfig"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/admin"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/database"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/history"
	historymigrations "github.com/agentydragon/ducktape/agentplane/egress/internal/history/migrations"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/informer"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/pgcancel"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/proxy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/upstream"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/kubeclient"
	llmingress "github.com/agentydragon/ducktape/agentplane/llm_ingress/embed"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	loglevelpb "github.com/agentydragon/ducktape/agentplane/proto/loglevel"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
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
	c, inference, err := loadRuntimeSettings()
	if err != nil {
		fmt.Fprintln(os.Stderr, "egress-proxy:", err)
		os.Exit(2)
	}
	var settings *egressconfig.Settings
	if c != nil {
		settings = c.settings
	}
	level, err := logLevel(settings)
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
	err = run(ctx, c, inference)
	shutdownTracing()
	if err != nil {
		slog.Error("egress-proxy stopped", "error", err)
		os.Exit(1)
	}
}

// logLevel reads log_level, else the deprecated log_levels root name; absent is INFO.
func logLevel(settings *egressconfig.Settings) (slog.Level, error) {
	if level := settings.GetLogLevel(); level != loglevelpb.LogLevel_LOG_LEVEL_UNSPECIFIED {
		return protosettings.SlogLevel(level), nil
	}
	switch settings.GetLogLevels()["root"] {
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
	// Keep API Priority and Fairness as the limiter for the Secret informer.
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
	socket, err := netlistener.Open(address)
	if err != nil {
		return nil, fmt.Errorf("%s listener: %w", name, err)
	}
	slog.Info("listening", "listener", name, "address", socket.Addr().String())
	return socket, nil
}

// serving treats a server shut down on purpose as done and anything else as the failure it is.
func serving(name string, err error) error {
	if err == nil || errors.Is(err, http.ErrServerClosed) || errors.Is(err, grpc.ErrServerStopped) {
		return nil
	}
	return fmt.Errorf("%s listener: %w", name, err)
}

func loadRuntimeSettings() (*config, *llmingress.Service, error) {
	_, egressConfigured := os.LookupEnv(configFileEnv)
	inference, err := llmingress.LoadIfConfigured()
	if err != nil {
		return nil, nil, fmt.Errorf("load LLM ingress settings: %w", err)
	}
	if !egressConfigured && inference == nil {
		return nil, nil, fmt.Errorf("either %s or AGENTPLANE_LLM_INGRESS_CONFIG_FILE is required", configFileEnv)
	}
	if !egressConfigured {
		return nil, inference, nil
	}
	c, err := loadConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("load egress settings: %w", err)
	}
	return &c, inference, nil
}

func run(ctx context.Context, c *config, inference *llmingress.Service) error {
	if c == nil {
		if inference == nil {
			return errors.New("no egress or inference settings loaded")
		}
		return serveInferenceOnly(ctx, inference)
	}
	if err := migrate.Run(ctx, c.databaseURL, historymigrations.Up); err != nil {
		return err
	}
	proxyListener, err := openListener("proxy", c.settings.GetForward().GetListenAddress())
	if err != nil {
		return err
	}
	defer proxyListener.Close()
	proxyTLS, err := listener.TLSConfig(c.settings.GetForward(), peertls.EgressProxyURI)
	if err != nil {
		return fmt.Errorf("proxy listener TLS configuration: %w", err)
	}
	if proxyTLS != nil {
		proxyListener = tls.NewListener(proxyListener, proxyTLS)
	}
	adminListener, err := openListener("admin", c.settings.GetAdminListenAddress())
	if err != nil {
		return err
	}
	defer adminListener.Close()
	return serve(ctx, *c, proxyListener, adminListener, inference)
}

func serveInferenceOnly(ctx context.Context, inference *llmingress.Service) error {
	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, inference.PolicyService(), identitycache.StandardGrace)
	if err != nil {
		return fmt.Errorf("start PolicyService Identity view: %w", err)
	}
	defer stopIdentities()
	return inference.Serve(ctx, policyClient, identities, identities.WaitCurrent, drainTimeout)
}

func serve(ctx context.Context, c config, proxyListener, adminListener net.Listener, inference *llmingress.Service) error {
	base, err := kubernetesConfig(c.settings.GetKubeconfig())
	if err != nil {
		return err
	}

	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, identitycache.PeerFromConfig(c.settings.GetPolicyService()), identitycache.StandardGrace)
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
		inferenceServer, inferenceGRPCServer, closeInferenceTransport, err = inference.NewHTTPServer(policyClient, identities)
		if err != nil {
			return err
		}
		defer closeInferenceTransport()
		if err := inference.GateIdentityReadiness(ctx, identities.WaitCurrent); err != nil {
			return err
		}
	}
	records, err := policyservice.Records(policyClient, c.settings.GetAllowedServiceAccountNamespaces())
	if err != nil {
		return fmt.Errorf("create live WorkloadCredential resolver: %w", err)
	}
	ca, err := tls.LoadX509KeyPair(c.settings.GetCaCert(), c.settings.GetCaKey())
	if err != nil {
		return fmt.Errorf("interception CA: %w", err)
	}
	roots, err := upstreamRoots(c.settings.GetUpstreamCaFile())
	if err != nil {
		return err
	}

	index := policy.NewIndex()
	if server := c.settings.GetLocalApiServer(); server != nil {
		index.LocalAPIServer = &policy.APIServer{Host: server.GetHost(), Port: int(server.GetPort()), Token: tokenFile(server.GetTokenFile())}
	}
	watcher, err := informer.New(base, informer.Config{
		Index: index, RulesNamespace: c.settings.GetRulesNamespace(), CredentialsNamespace: c.settings.GetCredentialsNamespace(),
		Identities: identities, PolicyService: policyClient,
	})
	if err != nil {
		return err
	}

	db, err := database.Open(c.databaseURL, "agentplane-egress-decision-history")
	if err != nil {
		return err
	}
	defer db.Close()
	store, err := history.NewStore(db, c.durations.decisionRetention, int(c.settings.GetDecisionHistorySize()))
	if err != nil {
		return err
	}
	decisions, err := history.NewLog(store, history.LogConfig{
		QueueSize: int(c.settings.GetDecisionQueueSize()), BatchSize: int(c.settings.GetDecisionBatchSize()), FlushTimeout: decisionFlushTimeout,
	})
	if err != nil {
		return err
	}
	defer decisions.Close()
	var postgresCancels *pgcancel.Bus
	if postgres := c.settings.GetPostgres(); postgres != nil {
		listenerStartupContext, cancelListenerStartup := context.WithTimeout(ctx, c.durations.postgresSetupTimeout)
		postgresCancels, err = pgcancel.NewBus(listenerStartupContext, db, c.databaseURL, ca.PrivateKey, int(postgres.GetCancelCapacity()), int(postgres.GetCancelWorkers()),
			c.durations.postgresCancelTimeout)
		cancelListenerStartup()
		if err != nil {
			return err
		}
		defer postgresCancels.Close()
	}
	changes, err := history.NewChanges(c.databaseURL, changesHeartbeat)
	if err != nil {
		return err
	}

	authentication, err := identity.NewAuthenticator(records)
	if err != nil {
		return err
	}
	proxyOptions := proxy.Options{
		CA: ca, UpstreamRoots: roots, Authentication: authentication, Policy: index,
		Upstream: upstream.NewResolver(c.exemptNetworks), RecordDenial: decisions.RecordDenial, CommitAdmission: decisions.CommitAdmission,
		TLSPassthroughTargets: c.settings.GetTlsPassthroughTargets(),
		FeatureGates: proxy.FeatureGates{
			GitSmartHTTP: c.settings.GetFeatureGates().GetGitSmartHttp(), GitHubAPI: c.settings.GetFeatureGates().GetGithubApi(),
		},
		GitHubAuthorTimeout:            c.durations.githubAuthorTimeout,
		GitHubStackPRLookupParallelism: int(c.settings.GetGithubStackPrLookupParallelism()),
		IdleTimeout:                    c.durations.idleTimeout,
		ReadHeaderTimeout:              c.durations.readHeaderTimeout,
	}
	if c.settings.GetPostgres() != nil {
		proxyOptions.PostgresCancels = postgresCancels
		proxyOptions.PostgresSetupTimeout = c.durations.postgresSetupTimeout
		proxyOptions.PostgresDrainGrace = c.durations.postgresDrainGrace
	}
	egress, err := proxy.New(proxyOptions)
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
