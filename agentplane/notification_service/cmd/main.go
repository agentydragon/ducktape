// Command notification-service serves subscriptions, works their sources into Session mailbox entries, and
// takes GitHub's webhooks.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication/fanout"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/bearer"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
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
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"go.opentelemetry.io/otel"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const (
	migrationOnlyDatabaseURLEnv = "AGENTPLANE_NOTIFICATIONS_DATABASE_URL"
	// shutdownGrace bounds how long open calls may finish once the process is told to stop.
	shutdownGrace = 5 * time.Second
	// readHeaderTimeout bounds a request's headers. There is no other server timeout: the operator's watches
	// stream for their lease, and the webhook handler bounds itself.
	readHeaderTimeout = 10 * time.Second
)

// run serves on the configured address, authenticating workload and service SVIDs.
func run(ctx context.Context, c config) error {
	if err := migrate.Run(ctx, c.DatabaseURL, migrations.Up); err != nil {
		return fmt.Errorf("migrate Notification Service database: %w", err)
	}
	grpcListener, err := netlistener.Open(c.RPC.ListenAddress)
	if err != nil {
		return fmt.Errorf("gRPC listener: %w", err)
	}
	defer grpcListener.Close()
	httpListener, err := net.Listen("tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.HTTPPort)))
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
	policyConnection, err := c.PolicyService.Dial()
	if err != nil {
		return fmt.Errorf("connect to PolicyService: %w", err)
	}
	defer policyConnection.Close()
	// Notifications always resolves workload credentials through PolicyService.
	callers, err := policyworkload.SVIDResolver(policypb.NewPolicyServiceClient(policyConnection), []string{c.Namespace})
	if err != nil {
		return err
	}
	db, err := postgres.Open(ctx, c.DatabaseURL, c.DatabaseMaxOpen, c.DatabaseMaxIdle)
	if err != nil {
		return fmt.Errorf("Notification Service PostgreSQL unavailable: %w", err)
	}
	defer db.Close()
	poolMetrics, err := registerDatabasePoolMetrics(otel.Meter("agentplane/notification_service/database"), db.Stats)
	if err != nil {
		return fmt.Errorf("initialize database pool metrics: %w", err)
	}
	defer poolMetrics.Unregister()
	hub, err := wakeups.Listen(ctx, c.DatabaseURL, wakeup.WorkChannel, wakeup.SubscriptionChannel, wakeup.GitHubReceiptChannel)
	if err != nil {
		return fmt.Errorf("Notification Service PostgreSQL listener unavailable: %w", err)
	}
	defer hub.Close()
	// The connection does not dial until its first call, so a peer that is down does not stop the service starting.
	dispatcherConnection, err := bearer.Dial(c.SessionDispatcher.Target, c.SessionDispatcher.TokenFile, seconds(c.SessionDispatcher.RequestTimeoutSeconds), c.SessionDispatcher.TLS)
	if err != nil {
		return err
	}
	defer dispatcherConnection.Close()
	actionEndpoint, err := c.Actions.grpcEndpoint()
	if err != nil {
		return err
	}
	var actionDialOptions []grpc.DialOption
	if actionEndpoint.tlsServerName != "" && c.Actions.TLS == nil {
		actionDialOptions = append(actionDialOptions,
			grpc.WithTransportCredentials(credentials.NewClientTLSFromCert(nil, actionEndpoint.tlsServerName)))
	}
	actionsConnection, err := bearer.Dial(actionEndpoint.target, c.Actions.TokenFile, seconds(c.Actions.RequestTimeoutSeconds), c.Actions.TLS, actionDialOptions...)
	if err != nil {
		return err
	}
	defer actionsConnection.Close()
	runner := transaction.New(db)
	subscriptions := subscriptionstore.New(db, runner, c.Quotas)
	retryMetrics, err := subscriptions.RegisterMailboxRetryMetrics(otel.Meter("agentplane/notification_service/subscriptions"))
	if err != nil {
		return fmt.Errorf("initialize mailbox retry metrics: %w", err)
	}
	defer retryMetrics.Unregister()
	publisher := publication.Adapter{Mode: c.GitHub.WakeMode}
	githubFanout := fanout.New(db, runner, subscriptions, dispatcherpb.NewSessionDispatcherClient(dispatcherConnection), publisher)
	receiptMetrics, err := githubFanout.RegisterReceiptMetrics(otel.Meter("agentplane/notification_service/github"))
	if err != nil {
		return fmt.Errorf("initialize GitHub receipt metrics: %w", err)
	}
	defer receiptMetrics.Unregister()
	actionsSource := &actions.Source{
		Service: actionpb.NewActionServiceClient(actionsConnection), Store: subscriptions,
		Mailbox: dispatcherpb.NewSessionDispatcherClient(dispatcherConnection),
	}
	// Source processing is independent of mailbox delivery and the destination being online.
	var githubAPI rpc.GitHub
	providers := map[string]sources.Provider{"actions": actionsSource}
	var webhookHandler http.Handler
	if c.githubEnabled() {
		if publisher.Mode == "app" {
			if err := githubFanout.CatchUp(ctx, c.GitHub.AppID); err != nil {
				return fmt.Errorf("schedule GitHub catch-up: %w", err)
			}
		}
		githubClient, err := githubclient.New(c.GitHub.Settings)
		if err != nil {
			return err
		}
		sharedState := githubstate.New(db, runner, time.Duration(c.GitHub.FreshnessSeconds)*time.Second, publisher)
		provider, err := github.NewProvider(githubClient, githubFanout, sharedState, c.GitHub.Settings)
		if err != nil {
			return err
		}
		githubAPI, providers["github"] = provider, provider
		webhookHandler = webhook.New(c.GitHub.Settings, c.GitHub.Retention, githubFanout)
	}

	options := rpc.Options{
		Store: subscriptions, Wakeups: hub,
		// The Action Service source authorizes a subscription the same way it reads one.
		Actions: actionsSource, GitHub: githubAPI,
		Sessions:               dispatcherpb.NewSessionDispatcherClient(dispatcherConnection),
		OperatorReaderServices: c.OperatorReaderServices,
		RequestTimeout:         seconds(c.RequestTimeoutSeconds),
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
	security, err := c.RPC.ServerCredentialsWithServices(peertls.NotificationsURI)
	if err != nil {
		return err
	}
	if security != nil {
		serverOptions = append(serverOptions, grpc.Creds(security))
	}
	grpcServer := grpc.NewServer(serverOptions...)
	notifications := rpc.NewNotifications(options)
	notificationspb.RegisterNotificationsServer(grpcServer, notifications)
	healthpb.RegisterHealthServer(grpcServer, health)
	routes := newRoutes(webhookHandler)
	server := &http.Server{Handler: observability.HTTPHandler(routes), ReadHeaderTimeout: readHeaderTimeout}

	// Each worker follows the commits on its own signal.
	workers := c.SourceWorkers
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
	maintenance := github.Maintenance{Fanout: githubFanout, Retention: c.GitHub.Retention}
	if c.githubEnabled() {
		maintenance.BranchRefreshInterval = time.Duration(c.GitHub.FreshnessSeconds) * time.Second
		maintenance.PRRepairInterval = c.GitHub.PRRepairInterval()
		maintenance.AppID = c.GitHub.AppID
	}
	failed := make(chan error, workers+4)
	// The workers outlive the listeners, so a claim in progress is released before the database closes: the
	// deferred cancel ends them, and the wait after it returns once they have released their claims.
	workContext, stopWorkers := context.WithCancel(context.WithoutCancel(ctx))
	running := runWorkers(workContext, workers+2, failed, func(ctx context.Context, index int) error {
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

	var result error
	select {
	case result = <-failed:
	case <-ctx.Done():
		result = ctx.Err()
	}
	health.Drain()
	notifications.Drain()
	stopped, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	// Stop the webhook listener before draining workload and backend gRPC calls.
	if err := server.Shutdown(stopped); err != nil {
		server.Close()
	}
	graceful.Stop(stopped, grpcServer)
	return result
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	handled, err := migrate.RunOnly(ctx, os.Args[1:], migrationOnlyDatabaseURLEnv, migrations.Up)
	if err != nil {
		slog.Error("Notification Service migration failed", "error", err)
		os.Exit(1)
	}
	if handled {
		return
	}
	c, err := loadConfig()
	if err != nil {
		slog.Error("invalid Notification Service configuration", "error", err)
		os.Exit(2)
	}
	shutdownTracing, err := observability.Init(ctx, "notification-service")
	if err != nil {
		slog.Error("Notification Service tracing setup failed", "error", err)
		os.Exit(1)
	}
	err = run(ctx, c)
	shutdownTracing()
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("Notification Service stopped", "error", err)
		os.Exit(1)
	}
}
