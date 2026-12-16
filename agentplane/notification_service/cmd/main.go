// Command notification-service serves subscriptions, works their sources into Session mailbox entries, and
// takes GitHub's webhooks.
package main

import (
	"context"
	"fmt"
	"maps"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication/fanout"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/bearer"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/durations"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/mailbox"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/actions"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github"
	githubclient "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client" // Distinguish GitHub transport from the Kubernetes client.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/webhook"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/notification_service/migrations"
	"github.com/agentydragon/ducktape/agentplane/observability"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	policyworkload "github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/probes"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/servicecmd"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"go.opentelemetry.io/otel"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const (
	// readHeaderTimeout bounds a request's headers. There is no other server timeout: the operator's watches
	// stream for their lease, and the webhook handler bounds itself.
	readHeaderTimeout = 10 * time.Second
)

// run serves on the configured address, authenticating workload and service SVIDs.
func run(ctx context.Context, c config) error {
	s := c.settings
	if err := migrate.Run(ctx, c.databaseURL, migrations.Up); err != nil {
		return fmt.Errorf("migrate Notification Service database: %w", err)
	}
	grpcListener, err := netlistener.Open(s.GetRpc().GetListenAddress())
	if err != nil {
		return fmt.Errorf("gRPC listener: %w", err)
	}
	defer grpcListener.Close()
	httpListener, err := net.Listen("tcp", net.JoinHostPort(s.GetHost(), strconv.Itoa(int(s.GetHttpPort()))))
	if err != nil {
		return fmt.Errorf("HTTP listener: %w", err)
	}
	defer httpListener.Close()
	return serve(ctx, c, grpcListener, httpListener)
}

// newRoutes keeps the HTTP listener for the signed GitHub webhook only. Workload methods are gRPC.
func newRoutes(webhookHandler http.Handler) http.Handler {
	routes := http.NewServeMux()
	if webhookHandler != nil {
		routes.Handle(webhook.Pattern, webhookHandler)
	}
	return routes
}

// serve answers until ctx ends or a worker or a listener fails: the gRPC servicers and signed webhook.
func serve(ctx context.Context, c config, grpcListener, httpListener net.Listener) error {
	s := c.settings
	policyConnection, err := c.policyService().Dial()
	if err != nil {
		return fmt.Errorf("connect to PolicyService: %w", err)
	}
	defer policyConnection.Close()
	// Notifications always resolves workload credentials through PolicyService.
	callers, err := policyworkload.SVIDResolver(policypb.NewPolicyServiceClient(policyConnection), []string{s.GetNamespace()})
	if err != nil {
		return err
	}
	db, err := postgres.Open(ctx, c.databaseURL, int(s.GetDatabaseMaxOpen()), int(s.GetDatabaseMaxIdle()))
	if err != nil {
		return fmt.Errorf("Notification Service PostgreSQL unavailable: %w", err)
	}
	defer db.Close()
	poolMetrics, err := observability.RegisterDatabasePoolMetrics(otel.Meter("agentplane/notification_service/database"), "agentplane_notifications", db.Stats)
	if err != nil {
		return fmt.Errorf("initialize database pool metrics: %w", err)
	}
	defer poolMetrics.Unregister()
	hub, err := wakeups.Listen(ctx, c.databaseURL, wakeup.WorkChannel, wakeup.SubscriptionChannel, wakeup.GitHubReceiptChannel)
	if err != nil {
		return fmt.Errorf("Notification Service PostgreSQL listener unavailable: %w", err)
	}
	defer hub.Close()
	// The connection does not dial until its first call, so a peer that is down does not stop the service starting.
	sessionDispatcher := s.GetSessionDispatcher()
	dispatcherConnection, err := bearer.Dial(sessionDispatcher.GetTarget(), sessionDispatcher.GetTokenFile(),
		durations.DispatcherRequestTimeout(sessionDispatcher), peertls.ClientTLSFromConfig(sessionDispatcher.GetTls()))
	if err != nil {
		return err
	}
	defer dispatcherConnection.Close()
	dispatcher := dispatcherpb.NewSessionDispatcherClient(dispatcherConnection)
	actionsSettings := s.GetActions()
	actionEndpoint, err := actionsEndpoint(actionsSettings.GetUrl())
	if err != nil {
		return err
	}
	var actionDialOptions []grpc.DialOption
	if actionEndpoint.tlsServerName != "" && actionsSettings.GetTls() == nil {
		actionDialOptions = append(actionDialOptions,
			grpc.WithTransportCredentials(credentials.NewClientTLSFromCert(nil, actionEndpoint.tlsServerName)))
	}
	actionsConnection, err := bearer.Dial(actionEndpoint.target, actionsSettings.GetTokenFile(), durations.ActionsRequestTimeout(actionsSettings),
		peertls.ClientTLSFromConfig(actionsSettings.GetTls()), actionDialOptions...)
	if err != nil {
		return err
	}
	defer actionsConnection.Close()
	runner := transaction.New(db)
	subscriptions := subscriptionstore.New(db, runner, c.quotas())
	retryMetrics, err := subscriptions.RegisterMailboxRetryMetrics(otel.Meter("agentplane/notification_service/subscriptions"))
	if err != nil {
		return fmt.Errorf("initialize mailbox retry metrics: %w", err)
	}
	defer retryMetrics.Unregister()
	githubSettings := s.GetGithub()
	publisher := publication.Adapter{Mode: githubSettings.GetWakeMode()}
	var delivery mailbox.Appender = dispatcher
	var scans []string
	if s.GetDispatcherSubscriptions() {
		if err := subscriptions.RetireLegacyWatches(ctx); err != nil {
			return fmt.Errorf("retire legacy watches: %w", err)
		}
	}
	if s.GetDiscoverDispatcherWatches() || s.GetDispatcherSubscriptions() {
		delivery = mailbox.Observations{Client: dispatcher, Legacy: !s.GetDispatcherSubscriptions()}
		scans = []string{"actions", "github"}
	}
	githubFanout := fanout.New(db, runner, subscriptions, delivery, publisher)
	receiptMetrics, err := githubFanout.RegisterReceiptMetrics(otel.Meter("agentplane/notification_service/github"))
	if err != nil {
		return fmt.Errorf("initialize GitHub receipt metrics: %w", err)
	}
	defer receiptMetrics.Unregister()
	actionsSource := &actions.Source{
		Service: actionpb.NewActionServiceClient(actionsConnection), Store: subscriptions,
		Mailbox: delivery,
	}
	options := rpc.Options{
		Store: subscriptions, Wakeups: hub,
		// The Action Service source authorizes a subscription the same way it reads one.
		Actions:                actionsSource,
		Sessions:               dispatcher,
		OperatorReaderServices: s.GetOperatorReaderServices(),
		RequestTimeout:         durations.RequestTimeout(s),
	}
	// Source processing is independent of mailbox delivery and the destination being online.
	maintenance := github.Maintenance{Fanout: githubFanout, Retention: githubSettings}
	providers := map[string]sources.Provider{"actions": actionsSource}
	var webhookHandler http.Handler
	if c.githubEnabled() {
		if publisher.Mode == "app" {
			if err := githubFanout.CatchUp(ctx, int64(githubSettings.GetAppId())); err != nil {
				return fmt.Errorf("schedule GitHub catch-up: %w", err)
			}
		}
		githubClient, err := githubclient.New(githubSettings, c.githubPrivateKey)
		if err != nil {
			return err
		}
		sharedState := githubstate.New(db, runner, durations.Freshness(githubSettings), publisher)
		provider, err := github.NewProvider(githubClient, githubFanout, sharedState, githubSettings)
		if err != nil {
			return err
		}
		prRefreshMetrics, err := provider.RegisterPRRefreshMetrics(otel.Meter("agentplane/notification_service/github"))
		if err != nil {
			return fmt.Errorf("initialize GitHub PR refresh metrics: %w", err)
		}
		defer prRefreshMetrics.Unregister()
		options.GitHub = provider
		providers["github"] = provider
		maintenance.Provider = provider
		webhookHandler = webhook.New(githubSettings, c.githubWebhookSecret, githubFanout)
	}

	// A worker that stops ends the process, so a ready replica's workers are running.
	health := probes.New(db, hub)
	methods := auth.HealthMethods()
	// A watch carries no deadline of its own, so the request timeout bounds its admission.
	notificationMethods, err := rpc.Methods(options, callers)
	if err != nil {
		return fmt.Errorf("configure Notification Service methods: %w", err)
	}
	maps.Copy(methods, notificationMethods)
	serverOptions := append(methods.ServerOptions(options.RequestTimeout), observability.GRPCServerOption())
	tlsConfig, err := listener.TLSConfigWithServices(s.GetRpc(), peertls.NotificationsURI)
	if err != nil {
		return err
	}
	security, err := peertls.ServerCredentials(tlsConfig)
	if err != nil {
		return err
	}
	serverOptions = append(serverOptions, grpc.Creds(security))
	grpcServer := grpc.NewServer(serverOptions...)
	notifications := rpc.NewNotifications(options)
	if s.GetDispatcherSubscriptions() {
		notifications.UseDispatcher(dispatcher)
	}
	notificationspb.RegisterNotificationsServer(grpcServer, notifications)
	healthpb.RegisterHealthServer(grpcServer, health)
	routes := newRoutes(webhookHandler)
	server := &http.Server{Handler: observability.HTTPHandler(routes), ReadHeaderTimeout: readHeaderTimeout}

	// Each worker follows the commits on its own signal.
	workers := int(s.GetSourceWorkers())
	signals := make([]<-chan struct{}, workers)
	for i := range signals {
		changes, unsubscribe, err := hub.Subscribe(wakeup.WorkChannel)
		if err != nil {
			return err
		}
		defer unsubscribe()
		signals[i] = changes
	}
	sourceWorker := &sources.Worker{Store: subscriptions, Providers: providers}
	receipts, unsubscribeReceipts, err := hub.Subscribe(wakeup.GitHubReceiptChannel)
	if err != nil {
		return err
	}
	defer unsubscribeReceipts()
	failed := make(chan error, workers+4+len(scans))
	// The workers outlive the listeners, so a claim in progress is released before the database closes: the
	// deferred cancel ends them, and the wait after it returns once they have released their claims.
	workContext, stopWorkers := context.WithCancel(context.WithoutCancel(ctx))
	running := runWorkers(workContext, workers+2+len(scans), failed, func(ctx context.Context, index int) error {
		if index >= workers+2 {
			return notifications.RunProvider(ctx, dispatcher, scans[index-workers-2])
		}
		if index == workers+1 {
			return githubFanout.RunReceipts(ctx, receipts)
		}
		if index == workers {
			return maintenance.Run(ctx)
		}
		return sourceWorker.Run(ctx, signals[index])
	})
	defer running.Wait()
	defer stopWorkers()
	go func() { failed <- fmt.Errorf("gRPC listener: %w", grpcServer.Serve(grpcListener)) }()
	go func() { failed <- fmt.Errorf("HTTP listener: %w", server.Serve(httpListener)) }()

	result := graceful.Wait(ctx, failed)
	health.Drain()
	notifications.Drain()
	stopped, cancel := graceful.DrainContext(ctx)
	defer cancel()
	_ = graceful.StopAfterHTTP(stopped, server, grpcServer)
	return result
}

func main() {
	servicecmd.Command[config]{
		Name: "Notification Service", TelemetryName: "notification-service",
		DatabaseURLEnv: databaseURLSecretEnv, Up: migrations.Up,
		Load: loadConfig, Run: run,
	}.Main()
}
