package runtimegateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeproxy/forwarding"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
)

// Server observes assigned Runtimes and serves HarnessHost and lifecycle calls.
type Server struct {
	config     *environmentsconfig.RuntimeGatewaySettings
	runtime    settings
	proxy      *forwarding.Gateway
	observer   *forwarding.AssignmentObserver
	reconnects atomic.Uint64
	rpc        *grpc.Server
	health     *health.Server
}

func New(config *environmentsconfig.RuntimeGatewaySettings) (*Server, error) {
	if config == nil {
		return nil, errors.New("runtime_gateway settings are required")
	}
	if err := protosettings.Validate(config); err != nil {
		return nil, err
	}
	validated, err := validateSettings(config)
	if err != nil {
		return nil, err
	}
	listenerCredentials, err := listener.ServerCredentialsWithServices(config.GetRpc(), peertls.RuntimeProxyURI)
	if err != nil {
		return nil, fmt.Errorf("Runtime gateway listener TLS: %w", err)
	}
	observer, err := forwarding.NewAssignmentObserver(forwarding.AssignmentObserverConfig{
		RunnerSecurity: validated.runnerSecurity, AssignmentTimeout: validated.assignmentTimeout, LivenessTimeout: validated.runtimeHeartbeatTimeout,
		MaxReconnectDelay: validated.maxReconnectDelay,
	})
	if err != nil {
		return nil, err
	}
	s := &Server{config: config, runtime: validated, observer: observer}
	proxy := forwarding.NewGatewayProxy(observer)
	s.proxy = proxy
	methods, err := proxy.Methods()
	if err != nil {
		return nil, err
	}
	for name, rule := range auth.HealthMethods() {
		methods[name] = rule
	}
	options := append(methods.ServerOptions(0), grpc.Creds(listenerCredentials), grpctracing.ServerOption(),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 30 * time.Second}))
	rpc := grpc.NewServer(append(options, requestvalidation.ServerOptions()...)...)
	proxy.RegisterGateway(rpc)
	healthServer := health.NewServer()
	healthServer.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	healthpb.RegisterHealthServer(rpc, healthServer)

	s.rpc, s.health = rpc, healthServer
	return s, nil
}

// Check uses the same freshness bound as admission.
func (s *Server) Check() error {
	if !s.observer.Synchronized() {
		return errors.New("Runtime assignment watch is not synchronized")
	}
	return nil
}

func (s *Server) Start(ctx context.Context) error {
	conn, err := s.environmentsConnection()
	if err != nil {
		return err
	}
	defer conn.Close()
	s.proxy.Authority = environmentruntimepb.NewLifecycleAuthorityServiceClient(conn)
	rpcListener, err := netlistener.Open(s.config.GetRpc().GetListenAddress())
	if err != nil {
		return fmt.Errorf("Runtime gateway gRPC listen: %w", err)
	}
	defer rpcListener.Close()
	metricsListener, err := net.Listen("tcp", s.config.GetMetricsBindAddress())
	if err != nil {
		return fmt.Errorf("Runtime gateway metrics listen: %w", err)
	}
	defer metricsListener.Close()
	healthListener, err := net.Listen("tcp", s.config.GetHealthProbeBindAddress())
	if err != nil {
		return fmt.Errorf("Runtime gateway health listen: %w", err)
	}
	defer healthListener.Close()

	group, ctx := errgroup.WithContext(ctx)
	// Calls that graceful.Stop lets finish still run over the Runtime connections, so those outlive ctx.
	routing, stopRouting := context.WithCancel(context.WithoutCancel(ctx))
	defer stopRouting()
	group.Go(func() error { return serveGRPC(ctx, rpcListener, s.rpc) })
	group.Go(func() error {
		return s.runtime.serveHTTP(ctx, metricsListener, observability.HTTPHandler(s.metricsRoutes()))
	})
	group.Go(func() error { return s.runtime.serveHTTP(ctx, healthListener, probeRoutes(s.Check)) })
	group.Go(func() error { return s.watchAssignments(routing, conn) })
	group.Go(func() error { return s.updateHealth(ctx) })

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		defer stopRouting()
		<-ctx.Done()
		s.health.Shutdown()
		closing, release := context.WithTimeout(context.Background(), s.runtime.shutdownTimeout)
		defer release()
		graceful.Stop(closing, s.rpc)
	}()

	err = group.Wait()
	<-stopped
	s.observer.Close()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (s *Server) watchAssignments(ctx context.Context, conn *grpc.ClientConn) error {
	client := environmentpb.NewEnvironmentServiceClient(conn)
	_ = streaming.FollowSnapshotsUpTo(ctx, s.runtime.maxReconnectDelay, func(stream context.Context) (bool, error) {
		// While gRPC is redialing, fail-fast calls just return the last dial
		// error. Wake on a channel transition. On a prolonged outage, let the
		// next call report the current error without timing out a healthy stream.
		if conn.GetState() == connectivity.TransientFailure {
			wait, cancel := context.WithTimeout(stream, s.runtime.assignmentTimeout)
			conn.WaitForStateChange(wait, connectivity.TransientFailure)
			cancel()
		}
		watch, err := client.WatchRuntimeAssignments(stream, &environmentpb.WatchRuntimeAssignmentsRequest{})
		if err != nil {
			return false, err
		}
		// The stream context cancels a stalled Recv. Runtime observers run under ctx.
		return s.observer.Follow(ctx, watch.Recv)
	}, func(err error) {
		slog.Warn("Runtime gateway assignment watch interrupted", "error", err)
		s.reconnects.Add(1)
	})
	return nil
}

func (s *Server) environmentsConnection() (*grpc.ClientConn, error) {
	credentials, err := s.runtime.environmentsTLS.Credentials()
	if err != nil {
		return nil, err
	}
	options := grpctracing.ClientOptions(credentials, grpc.WithNoProxy(), grpc.WithDisableRetry(),
		grpc.WithConnectParams(s.runtime.environmentsConnectParams()))
	return grpc.NewClient(s.config.GetEnvironmentsTarget(), options...)
}

func (s settings) environmentsConnectParams() grpc.ConnectParams {
	// gRPC applies jitter after capping the delay and uses BaseDelay directly
	// on the first retry. Keep both within the watch's reconnect budget.
	cfg := backoff.DefaultConfig
	cfg.MaxDelay = min(cfg.MaxDelay, max(time.Nanosecond, time.Duration(float64(s.maxReconnectDelay)/(1+cfg.Jitter))))
	cfg.BaseDelay = min(cfg.BaseDelay, cfg.MaxDelay)
	return grpc.ConnectParams{Backoff: cfg, MinConnectTimeout: s.environmentsMinConnectTimeout}
}

func (s *Server) updateHealth(ctx context.Context) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		status := healthpb.HealthCheckResponse_NOT_SERVING
		if s.Check() == nil {
			status = healthpb.HealthCheckResponse_SERVING
		}
		s.health.SetServingStatus("", status)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func serveGRPC(ctx context.Context, listener net.Listener, server *grpc.Server) error {
	err := server.Serve(listener)
	if ctx.Err() != nil || errors.Is(err, grpc.ErrServerStopped) {
		return nil
	}
	return fmt.Errorf("Runtime gateway gRPC listener stopped: %w", err)
}

func (s settings) serveHTTP(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{Handler: handler, ReadHeaderTimeout: s.httpReadHeaderTimeout}
	errCh := make(chan error, 1)
	go func() { errCh <- server.Serve(listener) }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
		}
		return nil
	case err := <-errCh:
		if ctx.Err() != nil || errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("Runtime gateway HTTP listener stopped: %w", err)
	}
}

func (s *Server) metricsRoutes() http.Handler {
	registry := prometheus.NewRegistry()
	registry.MustRegister(prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "agentplane_runtime_gateway_watch_reconnects_total", Help: "Assignment watch reconnect attempts."}, func() float64 { return float64(s.reconnects.Load()) }))
	registry.MustRegister(gatewayMetrics{s.observer})

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(prometheus.Gatherers{prometheus.DefaultGatherer, registry}, promhttp.HandlerOpts{}))
	return mux
}

func probeRoutes(ready func() error) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if err := ready(); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

type gatewayMetrics struct {
	observer *forwarding.AssignmentObserver
}

var (
	snapshotAge        = prometheus.NewDesc("agentplane_runtime_gateway_snapshot_age_seconds", "Age of the last complete assignment snapshot.", nil, nil)
	runtimeConnections = prometheus.NewDesc("agentplane_runtime_gateway_authenticated_connections", "Authenticated Runtime connections.", nil, nil)
	rejections         = prometheus.NewDesc("agentplane_runtime_gateway_admission_rejections_total", "Rejected Runtime routes by reason.", []string{"reason"}, nil)
)

func (gatewayMetrics) Describe(ch chan<- *prometheus.Desc) {
	ch <- snapshotAge
	ch <- runtimeConnections
	ch <- rejections
}

func (m gatewayMetrics) Collect(ch chan<- prometheus.Metric) {
	age, connected, rejected := m.observer.Stats()
	if age > 0 {
		ch <- prometheus.MustNewConstMetric(snapshotAge, prometheus.GaugeValue, age.Seconds())
	}
	ch <- prometheus.MustNewConstMetric(runtimeConnections, prometheus.GaugeValue, float64(connected))
	for reason, n := range rejected {
		ch <- prometheus.MustNewConstMetric(rejections, prometheus.CounterValue, float64(n), reason)
	}
}
