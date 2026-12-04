package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// EmbeddedService is the existing ingress handler and ModelConfig API configured for another
// process to host. It deliberately loads the same settings and virtual key as the standalone
// ingress, so authentication, attribution and provider forwarding have one implementation.
type EmbeddedService struct {
	config         config
	healthStatus   *health.Server
	stopHealthGate func()
	listenerReady  atomic.Bool
}

// LoadEmbeddedIfConfigured loads the standalone ingress settings for an embedding process. An
// absent settings path disables inference without requiring its virtual key or catalog.
func LoadEmbeddedIfConfigured() (*EmbeddedService, error) {
	if _, configured := os.LookupEnv(configFileEnv); !configured {
		return nil, nil
	}
	c, err := loadConfig()
	if err != nil {
		return nil, err
	}
	return &EmbeddedService{config: c}, nil
}

// PolicyService is the Identity source the ingress uses when it runs by itself. A combined egress
// process can instead reuse its existing PolicyService Identity view.
func (s *EmbeddedService) PolicyService() identitycache.Peer { return s.config.PolicyService }

// ListenAddress is the existing ingress listener address from its settings file.
func (s *EmbeddedService) ListenAddress() string { return s.config.RPC.ListenAddress }

// Ready is the combined listener's readiness verdict. The inference listener is independent of
// egress decision-history storage, but still waits for its own live Identity snapshot and for the
// HTTP server to enter its accept loop.
func (s *EmbeddedService) Ready() bool {
	if s == nil || s.healthStatus == nil || !s.listenerReady.Load() {
		return false
	}
	response, err := s.healthStatus.Check(context.Background(), &healthpb.HealthCheckRequest{})
	return err == nil && response.GetStatus() == healthpb.HealthCheckResponse_SERVING
}

// NewHTTPServer builds the same mTLS HTTP/2 and gRPC surface used by the standalone process, with
// the caller's live Identity view. It leaves readiness behavior to the caller, so standalone and
// embedded listeners can share the server while choosing whether to wait for the first snapshot.
// The returned cleanup closes only the provider transport's idle connections; Server.Shutdown owns
// active requests.
func (s *EmbeddedService) NewHTTPServer(
	policy policyservice.Lookup,
	identities *identitycache.Cache,
) (*http.Server, *grpc.Server, func(), error) {
	if s == nil {
		return nil, nil, nil, errors.New("LLM ingress is not configured")
	}
	callers, err := policyservice.SVIDResolver(policy, s.config.AllowedServiceAccountNamespaces)
	if err != nil {
		return nil, nil, nil, err
	}
	return s.newHTTPServer(callers, identities)
}

func (s *EmbeddedService) newHTTPServer(callers *auth.SVIDResolver, identities *identitycache.Cache) (*http.Server, *grpc.Server, func(), error) {
	handler, err := newIngressHandler(s.config, callers, identities, loggerFor(s.config.LogLevels))
	if err != nil {
		return nil, nil, nil, err
	}
	models := make(map[string]modelConfig, len(s.config.Models))
	for _, model := range s.config.Models {
		models[model.Model] = model
	}
	modelRule, err := auth.AnySubject(callers).AllowServiceCallers(s.config.ModelConfigServiceCallers)
	if err != nil {
		handler.transport.CloseIdleConnections()
		return nil, nil, nil, err
	}
	grpcServer, healthStatus := newModelConfigServerWithHealth(modelRule, &modelConfigService{models: models})
	tlsConfig, err := s.config.RPC.TLSConfigWithServices(peertls.LLMIngressURI)
	if err != nil {
		handler.transport.CloseIdleConnections()
		return nil, nil, nil, err
	}
	connState, err := peertls.ConfigureHTTPServerTLSExpiry(tlsConfig)
	if err != nil {
		handler.transport.CloseIdleConnections()
		return nil, nil, nil, err
	}
	tlsConfig.NextProtos = []string{"h2", "http/1.1"}
	server := &http.Server{
		Handler:           observability.HTTPHandler(rpcHandler(grpcServer, handler)),
		ReadHeaderTimeout: 10 * time.Second,
		TLSConfig:         tlsConfig,
		ConnState:         connState,
	}
	s.healthStatus = healthStatus
	return server, grpcServer, handler.transport.CloseIdleConnections, nil
}

// Serve owns the existing HTTP/2 and gRPC listener lifecycle. When waitForIdentity is non-nil, it
// gates readiness on the initial Identity snapshot without blocking listener startup. Both the
// standalone ingress and embedding process use this gate.
func (s *EmbeddedService) Serve(
	ctx context.Context,
	policy policyservice.Lookup,
	identities *identitycache.Cache,
	waitForIdentity func(context.Context) error,
	shutdownTimeout time.Duration,
) error {
	callers, err := policyservice.SVIDResolver(policy, s.config.AllowedServiceAccountNamespaces)
	if err != nil {
		return err
	}
	return s.serve(ctx, callers, identities, waitForIdentity, shutdownTimeout)
}

func (s *EmbeddedService) serve(
	ctx context.Context,
	callers *auth.SVIDResolver,
	identities *identitycache.Cache,
	waitForIdentity func(context.Context) error,
	shutdownTimeout time.Duration,
) error {
	listener, err := net.Listen("tcp", s.config.RPC.ListenAddress)
	if err != nil {
		return err
	}
	defer listener.Close()
	server, grpcServer, closeIdle, err := s.newHTTPServer(callers, identities)
	if err != nil {
		return err
	}
	defer closeIdle()
	if waitForIdentity != nil {
		if err := s.GateIdentityReadiness(ctx, waitForIdentity); err != nil {
			shutdownContext, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
			defer cancel()
			_ = s.Shutdown(shutdownContext, server, grpcServer)
			return err
		}
	}
	stopped := make(chan error, 1)
	go func() { stopped <- s.ServeHTTPServer(server, listener) }()
	loggerFor(s.config.LogLevels).Info("serving authenticated model inference and configuration", "address", listener.Addr().String())
	shutdown := func() error {
		shutdownContext, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		return s.Shutdown(shutdownContext, server, grpcServer)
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

// ServeHTTPServer shares the standalone and embedded HTTPS lifecycle and marks the listener ready
// only once net/http is accepting connections. The combined proxy uses Ready as its Pod readiness
// signal, so egress-history availability cannot withdraw a healthy direct inference endpoint.
func (s *EmbeddedService) ServeHTTPServer(server *http.Server, listener net.Listener) error {
	if server == nil || listener == nil {
		return errors.New("LLM ingress HTTP server and listener are required")
	}
	return server.ServeTLS(&readyListener{Listener: listener, ready: func() { s.listenerReady.Store(true) }}, "", "")
}

type readyListener struct {
	net.Listener
	ready func()
	once  sync.Once
}

func (l *readyListener) Accept() (net.Conn, error) {
	l.once.Do(l.ready)
	return l.Listener.Accept()
}

// GateIdentityReadiness makes this listener report NOT_SERVING until its caller's live Identity
// view has completed the first snapshot. Standalone ingress calls this through Serve, and a combined
// Egress process uses the same gate before starting the embedded listener.
func (s *EmbeddedService) GateIdentityReadiness(ctx context.Context, current func(context.Context) error) error {
	if s.healthStatus == nil {
		return errors.New("create the LLM ingress HTTP server before gating readiness")
	}
	if s.stopHealthGate != nil {
		return errors.New("LLM ingress identity readiness is already gated")
	}
	s.listenerReady.Store(false)
	s.stopHealthGate = identitycache.GateHealth(ctx, s.healthStatus, current)
	return nil
}

// Shutdown closes the HTTP server and gracefully stops its native gRPC service.
func (s *EmbeddedService) Shutdown(ctx context.Context, server *http.Server, grpcServer *grpc.Server) error {
	if server == nil || grpcServer == nil {
		return errors.New("LLM ingress HTTP and gRPC servers are required")
	}
	s.listenerReady.Store(false)
	if s.stopHealthGate != nil {
		s.stopHealthGate()
		s.stopHealthGate = nil
		s.healthStatus.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	}
	err := server.Shutdown(ctx)
	if err != nil {
		_ = server.Close()
	}
	graceful.Stop(ctx, grpcServer)
	return err
}

func rpcHandler(grpcServer *grpc.Server, httpHandler http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.ProtoMajor == 2 && strings.HasPrefix(request.Header.Get("Content-Type"), "application/grpc") {
			grpcServer.ServeHTTP(writer, request)
			return
		}
		httpHandler.ServeHTTP(writer, request)
	})
}
