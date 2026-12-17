package runtimegateway

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/environments/runtimeproxy"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/protobuf/types/known/emptypb"
)

const reportVersion = "runtime-gateway/shadow-v1"

// Server observes assigned Runtimes and serves HarnessHost and Executor calls.
type Server struct {
	config           *environmentsconfig.RuntimeGatewaySettings
	runtime          settings
	observer         *runtimeproxy.AssignmentObserver
	rpc              *grpc.Server
	health           *health.Server
	acknowledged     atomic.Bool
	streamGeneration atomic.Uint64
	replicaID        string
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
	observer, err := runtimeproxy.NewAssignmentObserver(runtimeproxy.AssignmentObserverConfig{
		RunnerSecurity: validated.runnerSecurity, LivenessTimeout: validated.reportTimeout,
		ReconnectDelay: validated.reportInterval,
	})
	if err != nil {
		return nil, err
	}
	s := &Server{config: config, runtime: validated, observer: observer}
	proxy := runtimeproxy.NewGatewayProxy(observer, s.lookup)
	methods, err := proxy.Methods()
	if err != nil {
		return nil, err
	}
	for name, rule := range auth.HealthMethods() {
		methods[name] = rule
	}
	options := append(methods.ServerOptions(0), grpc.Creds(listenerCredentials), observability.GRPCServerOption(),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 30 * time.Second}))
	rpc := grpc.NewServer(options...)
	proxy.RegisterGateway(rpc)
	healthServer := health.NewServer()
	healthServer.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	healthpb.RegisterHealthServer(rpc, healthServer)

	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		hostname = "runtime-gateway"
	}
	s.rpc, s.health, s.replicaID = rpc, healthServer, hostname+"-"+randomID()
	return s, nil
}

func (s *Server) lookup(ctx context.Context, uid string) (*environmentpb.RuntimeAssignment, error) {
	if err := s.Check(); err != nil {
		return nil, err
	}
	conn, err := s.environmentsConnection()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	result, err := environmentpb.NewEnvironmentServiceClient(conn).GetRuntimeAssignment(ctx, &environmentpb.GetRuntimeAssignmentRequest{EnvironmentUid: uid})
	return result.GetAssignment(), err
}

func randomID() string {
	return rand.Text()
}

// Check reports readiness after assignment synchronization and one acknowledged report.
func (s *Server) Check() error {
	if !s.observer.Synchronized() {
		return errors.New("Runtime assignment watch is not synchronized")
	}
	if !s.acknowledged.Load() {
		return errors.New("Runtime observation report is not acknowledged")
	}
	return nil
}

func (s *Server) Start(ctx context.Context) error {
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

	metrics := &http.Server{Handler: observability.HTTPHandler(metricsRoutes()), ReadHeaderTimeout: 10 * time.Second}
	probes := &http.Server{Handler: probeRoutes(s.Check), ReadHeaderTimeout: 10 * time.Second}
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() error { return serveGRPC(ctx, rpcListener, s.rpc) })
	group.Go(func() error { return serveHTTP(ctx, metricsListener, metrics) })
	group.Go(func() error { return serveHTTP(ctx, healthListener, probes) })
	group.Go(func() error { return s.watchAssignments(ctx) })
	group.Go(func() error { return s.report(ctx) })
	group.Go(func() error { return s.updateHealth(ctx) })

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		s.health.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
		closing, release := graceful.DrainContext(context.Background())
		defer release()
		graceful.Stop(closing, s.rpc)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = metrics.Shutdown(shutdownCtx)
		_ = probes.Shutdown(shutdownCtx)
	}()

	err = group.Wait()
	<-stopped
	s.observer.Close()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (s *Server) watchAssignments(ctx context.Context) error {
	for ctx.Err() == nil {
		if err := s.watchOnce(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("Runtime gateway assignment watch interrupted", "error", err)
		}
		if !wait(ctx, s.runtime.reportInterval) {
			return nil
		}
	}
	return nil
}

func (s *Server) watchOnce(ctx context.Context) error {
	connection, err := s.environmentsConnection()
	if err != nil {
		return err
	}
	defer connection.Close()
	watch, err := environmentpb.NewEnvironmentServiceClient(connection).WatchRuntimeAssignments(ctx, &emptypb.Empty{})
	if err != nil {
		return err
	}
	return s.observer.Follow(ctx, watch.Recv)
}

func (s *Server) report(ctx context.Context) error {
	for ctx.Err() == nil {
		s.acknowledged.Store(false)
		if err := s.reportOnce(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("Runtime gateway report stream interrupted", "error", err)
		}
		if !wait(ctx, s.runtime.reportInterval) {
			return nil
		}
	}
	return nil
}

func (s *Server) reportOnce(ctx context.Context) error {
	connection, err := s.environmentsConnection()
	if err != nil {
		return err
	}
	defer connection.Close()
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := environmentpb.NewRuntimeObservationServiceClient(connection).ReportRuntimeObservations(streamCtx)
	if err != nil {
		return err
	}
	generation := s.streamGeneration.Add(1)
	for {
		timeout := time.AfterFunc(s.runtime.reportTimeout, cancel)
		frame := s.observer.Report(s.replicaID, reportVersion, generation)
		err = stream.Send(frame)
		if err == nil {
			_, err = stream.Recv()
		}
		timeout.Stop()
		if err != nil {
			return err
		}
		s.acknowledged.Store(true)
		if !wait(ctx, s.runtime.reportInterval) {
			return nil
		}
	}
}

func (s *Server) environmentsConnection() (*grpc.ClientConn, error) {
	credentials, err := s.runtime.environmentsTLS.Credentials()
	if err != nil {
		return nil, err
	}
	options := observability.GRPCClientOptions(credentials, grpc.WithNoProxy(), grpc.WithDisableRetry())
	return grpc.NewClient(s.config.GetEnvironmentsTarget(), options...)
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

func serveHTTP(ctx context.Context, listener net.Listener, server *http.Server) error {
	errCh := make(chan error, 1)
	go func() { errCh <- server.Serve(listener) }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
		return nil
	case err := <-errCh:
		if ctx.Err() != nil || errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("Runtime gateway HTTP listener stopped: %w", err)
	}
}

func metricsRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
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

func wait(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
