package component

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/processpb"

	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/policy/client/routeaccess"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	env "github.com/agentydragon/ducktape/agentplane/controlplane/environments/controlplane"

	journalpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/journalauthorizationpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/wake"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/environmentinventory"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/migrations"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess/adminrule"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus/migrationspb"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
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

type Policy struct {
	client   policypb.PolicyServiceClient
	view     env.PolicyView
	sessions *reader.Index[sessionaccess.Rule]
	admins   *reader.Index[adminrule.Rule]
	// routes is nil when `route_grant_check` is disabled.
	routes *reader.Index[routeaccess.Rule]
}

// StartPolicy starts one set of read feeds before the two services start.
func (c Config) StartPolicy(ctx context.Context) (*Policy, func(), error) {
	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, c.policyService(), identitycache.StandardGrace)
	if err != nil {
		return nil, nil, fmt.Errorf("connect to PolicyService: %w", err)
	}
	s := c.settings
	sessionRules := sessionaccess.NewIndex()
	adminRules := adminaccess.NewIndex()
	dispatchEnvironmentRules := access.NewIndex()
	dispatchPolicyHealth := watchhealth.New()
	dispatchPolicyWatches := reader.NewWatches(dispatchPolicyHealth)
	policyWatches, err := reader.WatchPolicy(dispatchPolicyWatches, policyClient, s.GetPolicyNamespace(), identities)
	if err != nil {
		stopIdentities()
		return nil, nil, fmt.Errorf("configure Dispatcher policy watches: %w", err)
	}
	reader.WatchRules(policyWatches, sessionRules)
	reader.WatchRules(policyWatches, adminRules)
	reader.WatchRulesAndReport(policyWatches, dispatchEnvironmentRules, access.Ready)
	var routeRules *reader.Index[routeaccess.Rule]
	if s.GetRouteGrantCheck() == routeGrantCheckEnabled {
		routeRules = routeaccess.NewIndex()
		reader.WatchRules(policyWatches, routeRules)
	}

	state := &Policy{
		client: policyClient, sessions: sessionRules, admins: adminRules, routes: routeRules,
		view: env.PolicyView{Identities: identities, Rules: dispatchEnvironmentRules, Health: dispatchPolicyHealth},
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); dispatchPolicyWatches.Run(ctx) }()
	return state, func() {
		dispatchPolicyHealth.MarkDraining()
		cancel()
		<-done
		stopIdentities()
	}, nil
}

// SharePolicy supplies the process-owned feeds when both components use the same peer.
func (c Config) SharePolicy(state *Policy, environments *env.Config) {
	environments.SharePolicy(c.policyService(), c.settings.GetPolicyNamespace(), &state.view)
}

// Serve registers both APIs on the control plane listener.
func (c Config) Serve(ctx context.Context, rpcListener net.Listener, db *sql.DB, state *Policy, api env.EnvironmentAPI) error {
	rpcCredentials, err := listener.ServerCredentialsWithServices(c.settings.GetRpc(), peertls.SessionDispatcherURI)
	if err != nil {
		return fmt.Errorf("Gateway RPC listener TLS: %w", err)
	}

	s := c.settings
	timing := c.durations()
	queueStore := store.NewStore(db, int(s.GetMaxQueuedPerSession()), c.wakePolicy())
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	policyClient, identities := state.client, state.view.Identities
	hostTimeout := timing.harnessHostRequestTimeout
	local := api.Sessions(hostTimeout)
	wakeManager, err := wake.NewAtomicManager(local, queueStore)
	if err != nil {
		return err
	}
	catalog, err := environmentinventory.NewSource(local, identities)
	if err != nil {
		return err
	}
	dispatcherSVIDs, err := policyservice.PolicyScopedSVIDResolver(policyClient, identities)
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
	hub, err := wakeups.Listen(ctx, c.databaseURL, store.NotifyChannel, store.SessionNotifyChannel, store.MailboxNotifyChannel, store.ProviderNotifyChannel)
	if err != nil {
		return fmt.Errorf("Dispatcher PostgreSQL listener: %w", err)
	}
	defer hub.Close()
	host := &dispatcher.HarnessHostClient{
		Timeout:       hostTimeout,
		GatewayTLS:    c.runtimeGatewayTLS(),
		GatewayTarget: s.GetGatewayTarget(),
	}
	watched := environmentinventory.Watched{Inventory: catalog}
	activity := &dispatcher.HostActivityObserver{Store: queueStore, Catalog: watched, Client: host, Hub: hub}
	if sampler := s.GetCentralSampler(); sampler != nil {
		activity.Sampler = &dispatcher.CentralActivityClient{Target: sampler, Timeout: hostTimeout}
	}
	go func() { reportUnexpected(ctx, failed, "HarnessHost activity observer", activity.Run(ctx)) }()

	runtime := &dispatcher.SessionDeliveryRouter{Host: host, Store: queueStore, Target: s.GetCentralSampler()}

	sessionRules := state.sessions
	dispatchEnvironmentRules, dispatchPolicyHealth := state.view.Rules, state.view.Health
	dispatchPolicyReady := func() error {
		if !dispatchPolicyHealth.Available() {
			return errors.New("Dispatcher environment policy state is unavailable")
		}
		return nil
	}
	ready := make(chan struct{})
	worker := &dispatcher.DeliveryWorker{
		SessionRules: sessionRules, PolicyReady: dispatchPolicyReady,
		Store: queueStore, Catalog: watched, Wake: wakeManager,
		Delivery: runtime, Hub: hub, Ready: ready, Claims: claims,
	}
	noticeDebounce := store.NoticeDebounce{
		Quiet: timing.mailboxNoticeQuiet, MaxWait: timing.mailboxNoticeMaxWait,
		BatchableQuiet: timing.mailboxNoticeBatchableQuiet, BatchableMaxWait: timing.mailboxNoticeBatchableMaxWait,
	}
	noticeWorker := &dispatcher.MailboxNoticeWorker{
		Store: queueStore, Hub: hub, Caller: store.ServiceCaller{SPIFFEID: peertls.SessionsURI}, Debounce: noticeDebounce,
	}
	service := &dispatcher.Service{
		Host:  host,
		Store: queueStore, DispatcherServices: sets.New(c.dispatcherServices()...),
		Environments:     catalog,
		IdentityNames:    identities.LookupUID,
		EnvironmentNames: catalog.LookupEnvironmentName,
		SessionRules:     sessionRules, AdminRules: state.admins, EnvironmentRules: dispatchEnvironmentRules, PolicyReady: dispatchPolicyReady,
		RouteRules:    state.routes,
		CentralTarget: s.GetCentralSampler(), Hub: hub, WatchLease: timing.watchLease,
		WatchWriteTimeout:  s.GetWatchWriteTimeout().AsDuration(),
		DispatchLimits:     s.GetDispatchLimits(),
		SubscriptionLimits: s.GetSubscriptionLimits(),
		MailboxLimits: store.MailboxLimits{
			MessageBodyBytes:                int(s.GetMailboxMessageBodyLimitBytes()),
			UnacknowledgedMessagesPerSender: int(s.GetUnacknowledgedMailboxMessagesPerSender()),
		},
		MailboxNoticeDebounce: noticeDebounce,
		Claims:                claims,
	}
	appOnly, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		return err
	}
	sessionRPCs, err := c.sessionMethods(dispatcherSVIDs)
	if err != nil {
		return err
	}
	providers, err := auth.Services([]string{peertls.GitHubObserverURI, peertls.ActionsURI, peertls.ThreadsURI})
	if err != nil {
		return err
	}
	historyOnly, err := auth.Services([]string{peertls.HistoryIngressURI})
	if err != nil {
		return err
	}
	migrationDB, err := postgres.Open(ctx, c.databaseURL, 2, 1)
	if err != nil {
		return fmt.Errorf("open Dispatcher background migration pool: %w", err)
	}
	defer migrationDB.Close()
	runner, err := migrations.Background.Runner(migrationDB, background.OptionsFromConfig(s.GetBackgroundMigrations()))
	if err != nil {
		return fmt.Errorf("configure Dispatcher background migrations: %w", err)
	}
	versions, err := migrations.Provider(migrationDB)
	if err != nil {
		return fmt.Errorf("configure Dispatcher migration status: %w", err)
	}
	methods := auth.HealthMethods()
	methods[migrationspb.MigrationService_WatchMigrations_FullMethodName] = appOnly
	methods[journalpb.JournalAuthorizationService_CheckJournalExporter_FullMethodName] = historyOnly
	maps.Copy(methods, dispatcher.ProviderMethods(providers))
	maps.Copy(methods, sessionRPCs)
	reflectionRule, err := auth.AnySubject(dispatcherSVIDs).AllowServiceCallers(auth.ReflectionCallers(s.GetDispatcherServiceDelegation(), peertls.ActionsURI))
	if err != nil {
		return err
	}
	methods[discovery.Method] = reflectionRule
	if d := s.GetDispatcherServiceDelegation(); d != nil {
		methods, err = methods.WithConfiguredDelegation(d, identities, &dispatcherpb.SessionDispatcherService_ServiceDesc)
		if err != nil {
			return fmt.Errorf("configure service delegation: %w", err)
		}
	}
	// The Environment manager owns Environment handlers, policy watches and
	// lifecycle fencing. Reuse them without changing either service's delegation.
	if err := api.AddMethods(methods); err != nil {
		return err
	}
	healthServer, dispatcherReady := api.SharedHealth()
	admit := make(chan struct{})
	serverOptions := append(methods.ServerOptions(0), startupOptions(admit)...)
	serverOptions = append(serverOptions, api.WatchOption(), grpc.ChainUnaryInterceptor(actionstatus.Mark))
	serverOptions = append(serverOptions, requestvalidation.ServerOptions()...)
	if rpcCredentials != nil {
		serverOptions = append(serverOptions, grpc.Creds(rpcCredentials))
	}
	server := grpc.NewServer(append(
		serverOptions,
		grpctracing.ServerOption(),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             30 * time.Second,
			PermitWithoutStream: false,
		}),
	)...)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	journalpb.RegisterJournalAuthorizationServiceServer(server, dispatcher.JournalAuthorization{Store: queueStore})
	migrationspb.RegisterMigrationServiceServer(server, migrationstatus.New(migrationDB, versions, migrations.Background, s.GetBackgroundMigrations(), ctx.Done()))
	api.Register(server)
	if err := registerReflection(server); err != nil {
		return err
	}
	defer server.Stop()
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
			return errors.New("Environment inventory did not synchronize")
		}
	}
	go func() { reportUnexpected(ctx, failed, "Dispatcher delivery", worker.Run(ctx)) }()
	go func() { reportUnexpected(ctx, failed, "Mailbox notices", noticeWorker.Run(ctx)) }()
	if service.SubscriptionLimits != nil {
		go func() { reportUnexpected(ctx, failed, "Session subscriptions", service.RunSessionSubscriptions(ctx)) }()
	}
	select {
	case <-ready:
	case err := <-failed:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
	close(admit)
	migrationsDone := make(chan struct{})
	go func() {
		defer close(migrationsDone)
		runner.Run(ctx)
	}()
	defer func() {
		cancel()
		<-migrationsDone
	}()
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

func registerReflection(server *grpc.Server) error {
	apis := []*grpc.ServiceDesc{
		&dispatcherpb.SessionDispatcherService_ServiceDesc,
		&environmentpb.EnvironmentService_ServiceDesc,
		&journalpb.JournalAuthorizationService_ServiceDesc,
	}
	registered := server.GetServiceInfo()
	for _, api := range []*grpc.ServiceDesc{&executorpb.Executor_ServiceDesc, &processpb.ProcessService_ServiceDesc} {
		if _, enabled := registered[api.ServiceName]; enabled {
			apis = append(apis, api)
		}
	}
	return discovery.Register(server, apis...)
}

func (c Config) sessionMethods(subjects auth.SubjectResolver) (auth.Methods, error) {
	appOnly, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		return nil, err
	}
	grants := c.settings.GetServiceCallerMethods()
	legacy := c.settings.GetDispatcherServiceCallers()
	if grants == nil {
		return sessionMethods(subjects, legacy, appOnly)
	}
	if len(legacy) != 0 {
		return nil, errors.New("service_caller_methods and dispatcher_service_callers cannot be combined")
	}

	subject := auth.AnySubject(subjects)
	admission := dispatcher.AdmissionMethods(appOnly, subject)
	methods := dispatcher.Methods(subject)
	maps.Copy(methods, admission)
	byMethod := make(map[string][]string)
	for _, caller := range slices.Sorted(maps.Keys(grants.GetCallers())) {
		if err := auth.ValidateServiceCallers([]string{caller}); err != nil {
			return nil, fmt.Errorf("service_caller_methods: %w", err)
		}
		for _, name := range grants.GetCallers()[caller].GetMethods() {
			if _, ok := methods[name]; !ok {
				return nil, fmt.Errorf("service_caller_methods: unknown SessionDispatcherService RPC %q", name)
			}
			if admission.AllowsService(name, peertls.AppURI) && caller != peertls.AppURI {
				return nil, fmt.Errorf("service_caller_methods: %q is App-only", name)
			}
			byMethod[name] = append(byMethod[name], caller)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(methods)) {
		methods, err = methods.WithServiceCallers([]string{name}, byMethod[name])
		if err != nil {
			return nil, fmt.Errorf("service_caller_methods: %w", err)
		}
	}
	return methods, nil
}

func sessionMethods(subjects auth.SubjectResolver, serviceCallers []string, appOnly auth.Rule) (auth.Methods, error) {
	subjectRule := auth.AnySubject(subjects)
	dispatcherRule, err := subjectRule.AllowServiceCallers(serviceCallers)
	if err != nil {
		return nil, err
	}
	controlCallers := []string{peertls.AppURI}
	// Action Service uses the same configured Dispatcher grant as SubmitInput.
	// Other direct Dispatcher callers do not get Session admission control.
	if slices.Contains(serviceCallers, peertls.ActionsURI) {
		controlCallers = append(controlCallers, peertls.ActionsURI)
	}
	controlRule, err := subjectRule.AllowServiceCallers(controlCallers)
	if err != nil {
		return nil, err
	}
	methods := dispatcher.Methods(dispatcherRule)
	maps.Copy(methods, dispatcher.AdmissionMethods(appOnly, controlRule))
	return methods, nil
}

// Main loads deployment settings, runs migrations and serves until ctx is canceled.
// Its return value preserves the command's configuration and runtime exit codes.
// The inventory must complete its first snapshot before delivery can
// start. Hold only Dispatcher methods closed through that bootstrap window.
func startupOptions(ready <-chan struct{}) []grpc.ServerOption {
	prefix := "/" + dispatcherpb.SessionDispatcherService_ServiceDesc.ServiceName + "/"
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
