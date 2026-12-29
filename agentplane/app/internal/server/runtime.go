package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/linkage_servicepb"
	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/auth/session"
	"github.com/agentydragon/ducktape/agentplane/app/internal/drafts"
	"github.com/agentydragon/ducktape/agentplane/app/internal/environments"
	"github.com/agentydragon/ducktape/agentplane/app/internal/federation"
	apphttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	drafthttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/drafts"
	metadatahttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/metadata"
	sessionhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/sessions"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	"github.com/agentydragon/ducktape/agentplane/app/internal/journalcache"
	"github.com/agentydragon/ducktape/agentplane/app/internal/metadata"
	"github.com/agentydragon/ducktape/agentplane/app/internal/sessionclient"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/app/internal/status"
	"github.com/agentydragon/ducktape/agentplane/app/migrations"
	"github.com/agentydragon/ducktape/agentplane/app/publicconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"
	statspb "github.com/agentydragon/ducktape/agentplane/journal/stats/journalstatspb"
	"github.com/agentydragon/ducktape/agentplane/kubeclient"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/agentydragon/ducktape/agentplane/observability/otelsetup"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	dbmigrate "github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// Run owns process dependencies and their shutdown. Each API call continues to use the
// repository's generated Kubernetes, gRPC, and protobuf APIs; the process adds only composition.
func Run(ctx context.Context, config settings.Config) error {
	logger := slog.Default()
	shutdownTracing, err := otelsetup.Init(ctx, "agentplane-app")
	if err != nil {
		return fmt.Errorf("configure OpenTelemetry tracing: %w", err)
	}
	defer shutdownTracing()

	s := config.Settings
	if err := dbmigrate.Run(ctx, config.DatabaseURL, migrations.Up); err != nil {
		return fmt.Errorf("migrate app database: %w", err)
	}
	maxOpen, maxIdle := postgres.PoolLimits(s.GetDatabasePool())
	db, err := postgres.Open(ctx, config.DatabaseURL, maxOpen, maxIdle)
	if err != nil {
		return fmt.Errorf("open app PostgreSQL database: %w", err)
	}
	defer db.Close()
	db.SetConnMaxLifetime(30 * time.Minute)

	wakeupHub, err := wakeups.Listen(ctx, config.DatabaseURL, metadata.SessionMetadataChannel, drafts.DraftChannel, metadata.OperatorThreadStateChannel, session.SessionUpdatesChannel)
	if err != nil {
		return fmt.Errorf("start PostgreSQL update listener: %w", err)
	}
	defer wakeupHub.Close()

	baseClient := &http.Client{Timeout: 10 * time.Second, Transport: observability.HTTPTransport(http.DefaultTransport)}
	historyConn, err := svidclient.Dial(
		s.GetHistoryServiceTarget(), config.HistoryServiceRequestTimeout(),
		peertls.ClientTLSFromConfig(s.GetHistoryServiceTls()),
	)
	if err != nil {
		return fmt.Errorf("configure History Service reader: %w", err)
	}
	defer historyConn.Close()
	historyStats := statspb.NewJournalStatsServiceClient(historyConn)
	metadataStore := metadata.NewStore(db)
	dispatcher, err := sessionclient.NewSessionDispatcherClient(sessionclient.SessionDispatcherConfig{
		TLS: peertls.ClientTLSFromConfig(s.GetSessionDispatcherTls()), Target: s.GetSessionDispatcherTarget(),
		Timeout: config.SessionDispatcherRequestTimeout(),
	})
	if err != nil {
		return fmt.Errorf("configure Session Dispatcher: %w", err)
	}
	environmentPeer := s.GetEnvironmentService()
	environmentTimeout := config.EnvironmentServiceRequestTimeout()
	environmentConn, err := svidclient.Dial(environmentPeer.GetTarget(), environmentTimeout, peertls.ClientTLSFromConfig(environmentPeer.GetTls()))
	if err != nil {
		return fmt.Errorf("configure Environment Service client: %w", err)
	}
	defer environmentConn.Close()
	environmentClient := environmentpb.NewEnvironmentServiceClient(environmentConn)
	policyConnection, err := svidclient.Dial(
		s.GetPolicyServiceTarget(), 10*time.Second, peertls.ClientTLSFromConfig(s.GetPolicyServiceTls()),
	)
	if err != nil {
		return fmt.Errorf("configure Policy Service client: %w", err)
	}
	defer policyConnection.Close()
	policySetNames := policypb.NewPolicyServiceClient(policyConnection)

	oidc := config.OIDC
	var federator *federation.Client
	if oidc != nil {
		federator, err = federation.New(s.GetActionFederation(), baseClient, *oidc)
		if err != nil {
			return fmt.Errorf("configure Action Service federation: %w", err)
		}
	}
	appAuth, err := auth.New(auth.Config{
		OIDC: oidc, Database: db,
		StoreFederationTokens: federator != nil, SessionChanges: wakeupHub,
		HTTPClient: baseClient,
	})
	if err != nil {
		return fmt.Errorf("configure app authentication: %w", err)
	}

	actionTarget, err := grpcTargetFromHTTPURL(s.GetActionFederation().GetServiceUrl())
	if err != nil {
		return fmt.Errorf("configure Action Service gRPC client: %w", err)
	}
	actionCredentials, err := peertls.ClientTLSFromConfig(s.GetActionsTls()).Credentials()
	if err != nil {
		return err
	}
	actionConnection, err := grpc.NewClient(actionTarget, grpctracing.ClientOptions(actionCredentials, grpc.WithDisableRetry())...)
	if err != nil {
		return fmt.Errorf("configure Action Service linkage gRPC client: %w", err)
	}
	defer closeConnections([]*grpc.ClientConn{actionConnection})
	linkageClient := linkage_servicepb.NewLinkageServiceClient(actionConnection)
	var samplerHealth healthpb.HealthClient
	var samplerStats statspb.JournalStatsServiceClient
	if peer := s.GetSamplerStats(); peer != nil {
		conn, err := svidclient.Dial(peer.GetTarget(), 30*time.Second, peertls.ClientTLSFromConfig(peer.GetTls()))
		if err != nil {
			return fmt.Errorf("configure sampler journal stats: %w", err)
		}
		defer conn.Close()
		samplerHealth = healthpb.NewHealthClient(conn)
		samplerStats = statspb.NewJournalStatsServiceClient(conn)
	}
	facadeContext, stopFacades := context.WithCancel(context.WithoutCancel(ctx))
	defer stopFacades()
	var consoleConnector *environments.ConsoleConnector
	if s.GetKubevirtConsoleNamespace() != "" {
		kubeConfig, err := kubeclient.Config(s.GetKubeconfig())
		if err != nil {
			return fmt.Errorf("load Kubernetes config: %w", err)
		}
		consoleConnector, err = environments.NewConsoleConnector(kubeConfig)
		if err != nil {
			return fmt.Errorf("configure KubeVirt console client: %w", err)
		}
	}
	serviceStatus, healthConnections, err := newSystemStatus(config, samplerHealth)
	if err != nil {
		return err
	}
	defer closeConnections(healthConnections)

	environmentPresetsByName := map[string]*publicconfig.EnvironmentPreset{}
	for _, preset := range s.GetEnvironmentPresetList() {
		environmentPresetsByName[preset.GetName()] = preset
	}
	server := newHTTPServer(appAuth)
	sessionHandlers := sessionhttp.NewHandler(sessionhttp.Dependencies{
		EnvironmentPresets: environmentPresetsByName,
		SessionPresets:     s.GetSessionPresets(), Environments: environmentClient, Identities: policySetNames, Dispatcher: dispatcher,
		SessionMetadataOpener: metadataStore,
	})
	draftHandler := &drafthttp.Handler{Store: drafts.NewStore(db), Dispatcher: dispatcher, Updates: wakeupHub, DrainDone: server.DrainDone()}
	sessionMetadata := metadatahttp.NewHandler(metadatahttp.Dependencies{
		SessionPageSize: int(s.GetSessionPageSize()), NoticePageSize: s.GetNoticePageSize(),
		Store: metadataStore, Dispatcher: dispatcher,
		Updates: wakeupHub, DrainDone: server.DrainDone(),
	})
	appConfigHandler := apphttp.NewAppConfigHandler(config, policySetNames)
	statusHandler := apphttp.NewSystemStatusHandler(serviceStatus, journalcache.Start(facadeContext, samplerStats, historyStats), server.DrainDone())
	streams := streamhttp.Dependencies{
		Auth: appAuth, KubeVirtConsoleNamespace: s.GetKubevirtConsoleNamespace(), Environments: environmentClient,
		Federator: federator, Console: consoleConnector, Logger: logger,
	}
	if err := configureFacades(facadeContext, config, &streams); err != nil {
		return err
	}
	registerRoutes(server, routeOwners{
		appConfig: appConfigHandler, sessions: sessionHandlers, metadata: sessionMetadata, drafts: draftHandler,
		operatorLinkage: linkageClient, systemStatus: statusHandler,
		traceRelay: traceRelayHandler(), streams: streams,
	})
	return serve(ctx, config, server, appAuth)
}

func newSystemStatus(config settings.Config, samplerHealth healthpb.HealthClient) (*status.Checker, []*grpc.ClientConn, error) {
	s := config.Settings
	probes := make([]status.Probe, 0, 7)
	connections := make([]*grpc.ClientConn, 0, 5)
	if samplerHealth != nil {
		probe := status.GRPCHealthProbe("Sampler", samplerHealth)
		probe.JournalStore = apppb.JournalStore_JOURNAL_STORE_SAMPLER
		probes = append(probes, probe)
	}
	dialHealth := func(name, target string, tls *peertlsconfig.ClientTLS, store apppb.JournalStore) error {
		credentials, err := peertls.ClientTLSFromConfig(tls).Credentials()
		if err != nil {
			return err
		}
		connection, err := grpc.NewClient(target, grpctracing.ClientOptions(credentials)...)
		if err != nil {
			return fmt.Errorf("configure %s health client: %w", name, err)
		}
		connections = append(connections, connection)
		probe := status.GRPCHealthProbe(name, healthpb.NewHealthClient(connection))
		probe.JournalStore = store
		probes = append(probes, probe)
		return nil
	}
	for _, endpoint := range []struct {
		name, target string
		store        apppb.JournalStore
		tls          *peertlsconfig.ClientTLS
	}{
		{"Environments", s.GetEnvironmentService().GetTarget(), apppb.JournalStore_JOURNAL_STORE_UNSPECIFIED, s.GetEnvironmentService().GetTls()},
		{"History Service", s.GetHistoryServiceTarget(), apppb.JournalStore_JOURNAL_STORE_HISTORY, s.GetHistoryServiceTls()},
	} {
		if err := dialHealth(endpoint.name, endpoint.target, endpoint.tls, endpoint.store); err != nil {
			closeConnections(connections)
			return nil, nil, err
		}
	}
	for _, endpoint := range []struct {
		name, raw string
		tls       *peertlsconfig.ClientTLS
	}{
		{"Action Service", s.GetActionFederation().GetServiceUrl(), s.GetActionsTls()},
		{"Connection Service", s.GetConnectionServiceUrl(), s.GetConnectionServiceTls()},
		{"Egress proxy", s.GetEgressAdminUrl(), s.GetEgressAdminTls()},
	} {
		target, err := grpcTargetFromHTTPURL(endpoint.raw)
		if err != nil {
			closeConnections(connections)
			return nil, nil, fmt.Errorf("configure %s health target: %w", endpoint.name, err)
		}
		if err := dialHealth(endpoint.name, target, endpoint.tls, apppb.JournalStore_JOURNAL_STORE_UNSPECIFIED); err != nil {
			closeConnections(connections)
			return nil, nil, err
		}
	}
	checker, err := status.New(probes, config.SystemStatusTimeout())
	if err != nil {
		closeConnections(connections)
		return nil, nil, err
	}
	return checker, connections, nil
}

func grpcTargetFromHTTPURL(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", fmt.Errorf("expected an absolute HTTP(S) service URL")
	}
	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(parsed.Hostname(), port), nil
}

func serve(ctx context.Context, config settings.Config, app *httpServer, appAuth *auth.Auth) error {
	listener, err := netlistener.Open(config.Settings.GetListenAddress())
	if err != nil {
		return fmt.Errorf("listen for app HTTP: %w", err)
	}
	defer listener.Close()

	appCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	httpServer := &http.Server{
		Handler: appHTTPHandler(app.Handler(appAuth)), ReadHeaderTimeout: config.HTTPReadHeaderTimeout(),
		BaseContext: func(net.Listener) context.Context { return appCtx },
	}
	serveErrors := make(chan error, 1)
	go func() {
		err := httpServer.Serve(listener)
		if !errors.Is(err, http.ErrServerClosed) {
			serveErrors <- fmt.Errorf("HTTP server: %w", err)
		}
	}()

	var cause error
	select {
	case <-ctx.Done():
	case cause = <-serveErrors:
	}
	app.BeginDrain()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), config.ShutdownDrainTimeout())
	shutdownErr := httpServer.Shutdown(shutdownCtx)
	shutdownCancel()
	cancel()
	if cause != nil {
		return errors.Join(cause, shutdownErr)
	}
	if shutdownErr != nil {
		return fmt.Errorf("gracefully shut down app HTTP: %w", shutdownErr)
	}
	return nil
}

func closeConnections(connections []*grpc.ClientConn) {
	for _, connection := range connections {
		if err := connection.Close(); err != nil {
			slog.Warn("close gRPC health connection", "error", err)
		}
	}
}
