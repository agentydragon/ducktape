package controlplane

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/sessionaccess"

	"github.com/agentydragon/ducktape/agentplane/environments/access"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"
	ingress "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/identityclaims"
	"github.com/agentydragon/ducktape/agentplane/policy/inboxaccess"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/servicecmd"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/wake"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/sandboxinventory"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/migrations"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/sets"
)

func reportUnexpected(ctx context.Context, failed chan<- error, role string, err error) {
	if ctx.Err() != nil {
		return
	}
	if err == nil {
		err = fmt.Errorf("%s stopped unexpectedly", role)
	}
	failed <- fmt.Errorf("%s: %w", role, err)
}

func run(ctx context.Context, c config) error {
	if err := migrate.Run(ctx, c.databaseURL, migrations.Up); err != nil {
		return err
	}

	if c.environments == nil {
		return listenAndServe(ctx, c)
	}
	serve := func(ctx context.Context) error { return c.environments.RunEmbedded(ctx, c.databaseURL) }
	return runTogether(ctx, func(ctx context.Context) error {
		return listenAndServe(ctx, c)
	}, serve)
}

// Neither service can outlive its sibling. Join both before closing telemetry.
func runTogether(ctx context.Context, sessions, environments func(context.Context) error) error {
	group, ctx := errgroup.WithContext(ctx)
	start := func(name string, run func(context.Context) error) {
		group.Go(func() error {
			if err := run(ctx); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if ctx.Err() == nil {
				return fmt.Errorf("%s stopped unexpectedly", name)
			}
			return nil
		})
	}
	start("Sessions", sessions)
	start("Environments", environments)
	return group.Wait()
}

func listenAndServe(ctx context.Context, c config) error {
	rpcListener, err := netlistener.Open(c.settings.GetRpc().GetListenAddress())
	if err != nil {
		return fmt.Errorf("gRPC listener: %w", err)
	}
	defer rpcListener.Close()
	return serve(ctx, c, rpcListener)
}

// sendRulesReady is the condition the Dispatcher keeps on each PolicyBinding whose `session_inbox_access` rules
// it enforces for mailbox messages.
var sendRulesReady = reader.Condition{
	Type: "SessionMailboxAccessReady", Rules: "session mailbox send rules",
	Reason: "Enforced",
}

// serve uses the supplied shared gRPC listener.
func serve(ctx context.Context, c config, rpcListener net.Listener) error {
	rpcCredentials, err := listener.ServerCredentialsWithServices(c.settings.GetRpc(), peertls.SessionDispatcherURI)
	if err != nil {
		return fmt.Errorf("Gateway RPC listener TLS: %w", err)
	}
	db, err := postgres.Open(ctx, c.databaseURL, 8, 4)
	if err != nil {
		return fmt.Errorf("Dispatcher PostgreSQL unavailable: %w", err)
	}
	defer db.Close()
	s := c.settings
	timing := c.durations()
	queueStore := store.NewStore(db, int(s.GetMaxQueuedPerSession()))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, c.policyService(), identitycache.StandardGrace)
	if err != nil {
		return fmt.Errorf("connect to PolicyService: %w", err)
	}
	defer stopIdentities()
	runnerTimeout := timing.runnerRequestTimeout
	target, transport := c.environmentServiceTarget(), c.gatewayTLS()
	if c.environmentAPI != nil {
		// Dial this replica, including during cold start when the Service has no endpoints.
		addr, ok := rpcListener.Addr().(*net.TCPAddr)
		if !ok {
			return errors.New("embedded Environment API requires a TCP listener")
		}
		local := *addr
		if local.IP.IsUnspecified() {
			local.IP = net.IPv4(127, 0, 0, 1)
		}
		target = local.String()
		transport.ServerURI = peertls.SessionDispatcherURI
	}
	environmentConnection, err := svidclient.Dial(target, runnerTimeout, transport)
	if err != nil {
		return fmt.Errorf("dial EnvironmentService: %w", err)
	}
	defer environmentConnection.Close()
	environments := environmentpb.NewEnvironmentServiceClient(environmentConnection)
	var budget wake.WakeBudget = queueStore
	if s.GetEmbedEnvironments() && c.environments != nil && c.environments.SharesDatabase(c.databaseURL) {
		budget = store.SharedWakeBudget{Store: queueStore}
	}
	wakeManager, err := wake.NewManager(environments, s.GetSandboxNamespace(), budget)
	if err != nil {
		return err
	}
	catalog, err := sandboxinventory.New(environments, s.GetSandboxNamespace(), identities)
	if err != nil {
		return err
	}
	dispatcherSVIDs, err := policyservice.SVIDResolver(policyClient, []string{s.GetSandboxNamespace()})
	if err != nil {
		return fmt.Errorf("configure Gateway SVID authentication: %w", err)
	}
	failed := make(chan error, 10)
	var claims *dispatcher.SessionClaims
	if s.GetIdentityClaims() == identityClaimsEnabled {
		claims = dispatcher.NewSessionClaims(identityclaims.NewClient(policyClient), queueStore,
			timing.identityClaimTimeout, timing.identityClaimSyncInterval)
		go claims.Run(ctx)
	}
	go func() {
		reportUnexpected(ctx, failed, "Dispatcher tombstone retention", queueStore.RunTombstonePruner(ctx))
	}()
	hub, err := wakeups.Listen(ctx, c.databaseURL, store.NotifyChannel, store.SessionNotifyChannel, store.MailboxNotifyChannel, store.ProviderNotifyChannel)
	if err != nil {
		return fmt.Errorf("Dispatcher PostgreSQL listener: %w", err)
	}
	defer hub.Close()
	host := &dispatcher.HarnessHostClient{
		Namespace: s.GetSandboxNamespace(), Timeout: runnerTimeout,
		GatewayTLS:     c.gatewayTLS(),
		TargetTemplate: s.GetRunnerControlTargetTemplate(),
	}
	activity := &dispatcher.HostActivityObserver{Store: queueStore, Catalog: catalog, Client: host, Hub: hub, Namespace: s.GetSandboxNamespace()}
	if sampler := s.GetCentralSampler(); sampler != nil {
		activity.Sampler = &dispatcher.CentralActivityClient{Target: sampler, Timeout: runnerTimeout}
	}
	go func() { reportUnexpected(ctx, failed, "HarnessHost activity observer", activity.Run(ctx)) }()

	runtime := &dispatcher.SessionDeliveryRouter{Host: host, Store: queueStore, Target: s.GetCentralSampler()}

	// Dispatcher admission owns this policy view independently of the Environments process.
	sessionRules := sessionaccess.NewIndex()
	dispatchEnvironmentRules := access.NewIndex()
	dispatchPolicyHealth := watchhealth.New()
	dispatchPolicyWatches := reader.NewWatches(dispatchPolicyHealth)
	policyWatches, err := reader.WatchPolicy(dispatchPolicyWatches, policyClient, s.GetPolicyNamespace(), identities)
	if err != nil {
		return fmt.Errorf("configure Dispatcher policy watches: %w", err)
	}
	reader.WatchRules(policyWatches, sessionRules)
	reader.WatchRulesAndReport(policyWatches, dispatchEnvironmentRules, access.Ready)
	dispatchSendRules := inboxaccess.NewRules()
	reader.WatchRulesAndReport(policyWatches, dispatchSendRules, sendRulesReady)
	go dispatchPolicyWatches.Run(ctx)
	defer dispatchPolicyHealth.MarkDraining()
	dispatchPolicyReady := func() error {
		if !dispatchPolicyHealth.Available() {
			return errors.New("Dispatcher environment policy state is unavailable")
		}
		return nil
	}
	ready := make(chan struct{})
	worker := &dispatcher.DeliveryWorker{
		SessionRules: sessionRules, PolicyReady: dispatchPolicyReady,
		Store: queueStore, Catalog: catalog, Wake: wakeManager,
		Delivery: runtime, Hub: hub, Ready: ready, Claims: claims,
	}
	noticeDebounce := store.NoticeDebounce{
		Quiet: timing.mailboxNoticeQuiet, MaxWait: timing.mailboxNoticeMaxWait,
	}
	noticeWorker := &dispatcher.MailboxNoticeWorker{
		Store: queueStore, Hub: hub, Caller: store.ServiceCaller{SPIFFEID: peertls.SessionsURI}, Debounce: noticeDebounce,
	}
	var history dispatcher.NativeHistory
	if cfg := s.GetHandoffHistory(); cfg != nil {
		tls := peertls.ClientTLSFromConfig(cfg.GetTls())
		if tls == nil || tls.ServerURI != peertls.HistoryIngressURI {
			return fmt.Errorf("handoff requires verified History ingress TLS")
		}
		if err := tls.ValidateCaller(peertls.SessionsURI); err != nil {
			return err
		}
		conn, err := svidclient.Dial(cfg.GetTarget(), runnerTimeout, tls)
		if err != nil {
			return err
		}
		defer conn.Close()
		history = ingress.NewNativeJournalPlacementClient(conn)
	}
	service := &dispatcher.Service{
		Host: host, History: history,
		Store: queueStore, DispatcherServices: sets.New(s.GetDispatcherServiceCallers()...),
		Sandboxes:    catalog,
		SessionRules: sessionRules, EnvironmentRules: dispatchEnvironmentRules, PolicyReady: dispatchPolicyReady,
		CentralTarget: s.GetCentralSampler(), Hub: hub, WatchLease: timing.dispatcherWatchLease,
		SubscriptionLimits: s.GetSubscriptionLimits(),
		MailboxLimits: store.MailboxLimits{
			MessageBodyBytes:                int(s.GetMailboxMessageBodyLimitBytes()),
			UnacknowledgedMessagesPerSender: int(s.GetUnacknowledgedMailboxMessagesPerSender()),
		},
		MailboxNoticeDebounce: noticeDebounce,
		SendRules:             dispatchSendRules,
		Claims:                claims,
	}
	dispatcherRule, err := auth.AnySubject(dispatcherSVIDs).AllowServiceCallers(s.GetDispatcherServiceCallers())
	if err != nil {
		return err
	}
	appOnly, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		return err
	}
	closeRule, err := auth.AnySubject(dispatcherSVIDs).AllowServiceCallers([]string{peertls.AppURI})
	if err != nil {
		return err
	}
	providers, err := auth.Services([]string{peertls.GitHubObserverURI, peertls.NotificationsURI, peertls.ActionsURI})
	if err != nil {
		return err
	}
	methods := auth.HealthMethods()
	maps.Copy(methods, dispatcher.ProviderMethods(providers))
	maps.Copy(methods, dispatcher.Methods(dispatcherRule))
	maps.Copy(methods, dispatcher.AdmissionMethods(appOnly, closeRule))

	if d := s.GetDispatcherServiceDelegation(); d != nil {
		delegation := auth.ServiceDelegationFromConfig(d)
		methods, err = methods.WithServiceDelegation(delegation.Methods, delegation.Actors, identities)
		if err != nil {
			return fmt.Errorf("configure service delegation: %w", err)
		}
	}
	// The embedded manager owns Environment handlers, policy watches and
	// lifecycle fencing. Reuse them without changing either service's delegation.
	var healthServer *health.Server
	var dispatcherReady func()
	var registerEnvironment func(*grpc.Server)
	var watchOption grpc.ServerOption
	if c.environmentAPI != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-failed:
			return err
		case api := <-c.environmentAPI:
			if err := api.AddMethods(methods); err != nil {
				return err
			}
			healthServer, dispatcherReady = api.SharedHealth()
			registerEnvironment = api.Register
			watchOption = api.WatchOption()
		}
	}
	admit := make(chan struct{})
	serverOptions := append(methods.ServerOptions(0), startupOptions(admit)...)
	if watchOption != nil {
		serverOptions = append(serverOptions, watchOption)
	}
	if rpcCredentials != nil {
		serverOptions = append(serverOptions, grpc.Creds(rpcCredentials))
	}
	server := grpc.NewServer(append(
		serverOptions,
		observability.GRPCServerOption(),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             30 * time.Second,
			PermitWithoutStream: false,
		}),
	)...)
	dispatcherpb.RegisterSessionDispatcherServer(server, service)
	if registerEnvironment != nil {
		registerEnvironment(server)
	}
	defer server.Stop()
	if healthServer == nil {
		healthServer = health.NewServer()
		healthServer.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
		dispatcherReady = func() { healthServer.SetServingStatus("", healthpb.HealthCheckResponse_SERVING) }
	}
	healthpb.RegisterHealthServer(server, healthServer)
	go func() { reportUnexpected(ctx, failed, "gRPC listener", server.Serve(rpcListener)) }()
	go func() { reportUnexpected(ctx, failed, "Environment inventory", catalog.Run(ctx)) }()
	synced := make(chan bool, 1)
	go func() { synced <- catalog.WaitSynced(ctx) }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-failed:
		return err
	case ok := <-synced:
		if !ok {
			return errors.New("Sandbox inventory did not synchronize")
		}
	}
	go func() { reportUnexpected(ctx, failed, "Dispatcher delivery", worker.Run(ctx)) }()
	go func() { reportUnexpected(ctx, failed, "Mailbox notices", noticeWorker.Run(ctx)) }()
	select {
	case <-ready:
	case err := <-failed:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
	close(admit)
	go func() {
		if identities.WaitCurrent(ctx) == nil {
			dispatcherReady()
		}
	}()
	result := graceful.Wait(ctx, failed)
	// Shutdown also ignores a racing first snapshot or Environment recovery.
	healthServer.Shutdown()
	cancel()
	closing, release := graceful.DrainContext(context.Background())
	defer release()
	graceful.Stop(closing, server)
	return result
}

// Main loads deployment settings, runs migrations and serves until ctx is canceled.
// Its return value preserves the command's configuration and runtime exit codes.
func Main(ctx context.Context, args []string) int {
	return servicecmd.Command[config]{
		Name: "Control Plane", TelemetryName: "runner-gateway",
		DatabaseURLEnv: dispatcherDatabaseURLEnv, Up: migrations.Up,
		Load: loadConfig, Run: run,
	}.Execute(ctx, args)
}

// The embedded inventory must reach EnvironmentService before delivery can
// start. Hold only Dispatcher methods closed through that bootstrap window.
func startupOptions(ready <-chan struct{}) []grpc.ServerOption {
	prefix := "/" + dispatcherpb.SessionDispatcher_ServiceDesc.ServiceName + "/"
	check := func(method string) error {
		if !strings.HasPrefix(method, prefix) {
			return nil
		}
		select {
		case <-ready:
			return nil
		default:
			return status.Error(codes.Unavailable, "Session delivery is starting")
		}
	}
	return []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
			if err := check(info.FullMethod); err != nil {
				return nil, err
			}
			return handler(ctx, req)
		}),
		grpc.ChainStreamInterceptor(func(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
			if err := check(info.FullMethod); err != nil {
				return err
			}
			return handler(srv, stream)
		}),
	}
}
