// Command github-observer reconciles GitHub watches and publishes events to Dispatcher.
package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/snapshot"

	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
	"github.com/agentydragon/ducktape/agentplane/github_observer/publicrepo"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication/fanout"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/durations"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/mailbox"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github"
	githubclient "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/client" // Distinguish GitHub transport from the Kubernetes client.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication"
	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/webhook"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/github_observer/migrations"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/probes"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/servicecmd"
	"go.opentelemetry.io/otel"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const (
	// The webhook handler bounds its own processing time.
	readHeaderTimeout = 10 * time.Second
)

// run serves on the configured address, serving health probes and the signed webhook.
func run(ctx context.Context, c config) error {
	s := c.settings
	if err := migrate.Run(ctx, c.databaseURL, migrations.Up); err != nil {
		return fmt.Errorf("migrate GitHub Observer database: %w", err)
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
	db, err := postgres.Open(ctx, c.databaseURL, int(s.GetDatabaseMaxOpen()), int(s.GetDatabaseMaxIdle()))
	if err != nil {
		return fmt.Errorf("GitHub Observer PostgreSQL unavailable: %w", err)
	}
	defer db.Close()
	poolMetrics, err := observability.RegisterDatabasePoolMetrics(otel.Meter("agentplane/github_observer/database"), "agentplane_github_observer", db.Stats)
	if err != nil {
		return fmt.Errorf("initialize database pool metrics: %w", err)
	}
	defer poolMetrics.Unregister()
	hub, err := wakeups.Listen(ctx, c.databaseURL, wakeup.WorkChannel, wakeup.GitHubReceiptChannel)
	if err != nil {
		return fmt.Errorf("GitHub Observer PostgreSQL listener unavailable: %w", err)
	}
	defer hub.Close()
	// The connection does not dial until its first call, so a peer that is down does not stop the service starting.
	sessionDispatcher := s.GetSessionDispatcher()
	dispatcherConnection, err := svidclient.Dial(sessionDispatcher.GetTarget(),
		durations.DispatcherRequestTimeout(sessionDispatcher), peertls.ClientTLSFromConfig(sessionDispatcher.GetTls()))
	if err != nil {
		return err
	}
	defer dispatcherConnection.Close()
	dispatcher := dispatcherpb.NewSessionDispatcherServiceClient(dispatcherConnection)
	runner := transaction.New(db)
	subscriptions := subscriptionstore.New(db, runner)
	retryMetrics, err := subscriptions.RegisterMailboxRetryMetrics(otel.Meter("agentplane/github_observer/subscriptions"))
	if err != nil {
		return fmt.Errorf("initialize mailbox retry metrics: %w", err)
	}
	defer retryMetrics.Unregister()
	watchMetrics, err := subscriptions.RegisterWatchMetrics(otel.Meter("agentplane/github_observer/subscriptions"))
	if err != nil {
		return fmt.Errorf("initialize subscription metrics: %w", err)
	}
	defer watchMetrics.Unregister()
	app := c.githubApp
	publisher := publication.Adapter{Mode: wakeMode(app)}
	delivery := mailbox.Observations{Client: dispatcher}
	githubFanout := fanout.New(db, runner, subscriptions, delivery, publisher)
	receiptMetrics, err := githubFanout.RegisterReceiptMetrics(otel.Meter("agentplane/github_observer/github"))
	if err != nil {
		return fmt.Errorf("initialize GitHub receipt metrics: %w", err)
	}
	defer receiptMetrics.Unregister()
	if err := githubFanout.RegisterPassMetrics(otel.Meter("agentplane/github_observer/github")); err != nil {
		return fmt.Errorf("initialize GitHub pass metrics: %w", err)
	}
	options := rpc.Options{
		Store:          subscriptions,
		RequestTimeout: durations.RequestTimeout(s),
	}
	// Source processing is independent of mailbox delivery and the destination being online.
	maintenance := github.Maintenance{Fanout: githubFanout, Retention: s.GetGithub()}
	providers := map[string]sources.Provider{}
	var webhookHandler http.Handler
	sharedState := githubstate.New(db, runner, durations.AppFreshness(app),
		durations.AppMergeabilityRecheck(app),
		publisher)
	hints := &hintServer{}
	if c.githubEnabled() {
		if publisher.Mode == "app" {
			if err := githubFanout.CatchUp(ctx, int64(app.GetAppId())); err != nil {
				return fmt.Errorf("schedule GitHub catch-up: %w", err)
			}
		}
		githubClient, err := githubclient.New(app, c.githubPrivateKey)
		if err != nil {
			return err
		}

		hints.state, hints.appID = sharedState, int64(app.GetAppId())
		provider, err := github.NewProvider(githubClient, githubFanout, sharedState, app, durations.SourceFailureRetry(s))
		if err != nil {
			return err
		}
		prRefreshMetrics, err := provider.RegisterPRRefreshMetrics(otel.Meter("agentplane/github_observer/github"))
		if err != nil {
			return fmt.Errorf("initialize GitHub PR refresh metrics: %w", err)
		}
		defer prRefreshMetrics.Unregister()
		options.GitHub = provider
		providers["github"] = provider
		maintenance.Provider = provider
		webhookHandler = webhook.New(app, s.GetGithub(), c.githubWebhookSecret, githubFanout)
	}

	// A worker that stops ends the process, so a ready replica's workers are running.
	health := probes.New(db, hub)
	methods := auth.HealthMethods()
	reads, err := auth.Services([]string{peertls.ActionsURI})
	if err != nil {
		return err
	}
	methods[readspb.GitHubReadsService_GetRepositoryVisibility_FullMethodName] = reads
	methods[readspb.GitHubObservationsService_GetBranch_FullMethodName] = reads
	methods[readspb.GitHubObservationsService_GetPullRequest_FullMethodName] = reads
	methods[readspb.GitHubHintsService_Nudge_FullMethodName] = reads
	visibility, err := publicrepo.NewVisibility(publicrepo.GitHubAPIBaseURL)
	if err != nil {
		return err
	}
	visibility.Budget, err = github.NewAnonymousBudget(sharedState, otel.Meter("agentplane/github_observer/github"))
	if err != nil {
		return err
	}
	serverOptions := append(methods.ServerOptions(options.RequestTimeout), observability.GRPCServerOption())
	tlsConfig, err := listener.TLSConfigWithServices(s.GetRpc(), sessionDispatcher.GetTls().GetClientUri())
	if err != nil {
		return err
	}
	security, err := peertls.ServerCredentials(tlsConfig)
	if err != nil {
		return err
	}
	serverOptions = append(serverOptions, grpc.Creds(security))
	grpcServer := grpc.NewServer(serverOptions...)
	dispatcherProvider := rpc.NewProvider(options)
	healthpb.RegisterHealthServer(grpcServer, health)
	readspb.RegisterGitHubHintsServiceServer(grpcServer, hints)
	readspb.RegisterGitHubReadsServiceServer(grpcServer, &publicrepo.Server{Visibility: visibility})
	if c.githubEnabled() {
		readspb.RegisterGitHubObservationsServiceServer(grpcServer, &snapshot.Server{DB: db, AppID: int64(app.GetAppId()), MaxAge: durations.AppFreshness(app)})
	}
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
	sourceWorker := &sources.Worker{
		Store: subscriptions, Providers: providers, FailureRetry: durations.SourceFailureRetry(s),
	}
	receipts, unsubscribeReceipts, err := hub.Subscribe(wakeup.GitHubReceiptChannel)
	if err != nil {
		return err
	}
	defer unsubscribeReceipts()
	failed := make(chan error, workers+5)
	// The workers outlive the listeners, so a claim in progress is released before the database closes: the
	// deferred cancel ends them, and the wait after it returns once they have released their claims.
	workContext, stopWorkers := context.WithCancel(context.WithoutCancel(ctx))
	running := runWorkers(workContext, workers+3, failed, func(ctx context.Context, index int) error {
		if index == workers+2 {
			return dispatcherProvider.RunProvider(ctx, dispatcher)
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
	stopped, cancel := graceful.DrainContext(ctx)
	defer cancel()
	_ = graceful.StopAfterHTTP(stopped, server, grpcServer)
	return result
}

func main() {
	servicecmd.Command[config]{
		Name: "GitHub Observer", TelemetryName: "github-observer",
		DatabaseURLEnv: settingPrefix + "DATABASE_URL", Up: migrations.Up,
		Load: loadConfig, Run: run,
	}.Main()
}
