package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	"github.com/agentydragon/ducktape/agentplane/net/httptls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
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
	// grants is the LLM route grant view of the last server built; readiness also waits for its first snapshot.
	grants routeGrantView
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
func (s *EmbeddedService) PolicyService() identitycache.Peer {
	return identitycache.PeerFromConfig(s.config.settings.GetPolicyService())
}

// ListenAddress is the existing ingress listener address from its settings file.
func (s *EmbeddedService) ListenAddress() string {
	return s.config.settings.GetRpc().GetListenAddress()
}

// NewHTTPServer builds the same mTLS HTTP/2 and gRPC surface used by the standalone process, with
// the caller's live Identity view, and follows the LLM route grants until ctx ends. It leaves readiness
// behavior to the caller, so standalone and embedded listeners can share the server while choosing
// whether to wait for the first snapshot. The returned cleanup closes only the provider transport's
// idle connections; Server.Shutdown owns active requests.
func (s *EmbeddedService) NewHTTPServer(
	ctx context.Context,
	policy policypb.PolicyServiceClient,
	identities *identitycache.Cache,
) (*http.Server, *grpc.Server, func(), error) {
	if s == nil {
		return nil, nil, nil, errors.New("LLM ingress is not configured")
	}
	callers, grants, err := s.policyViews(ctx, policy, identities)
	if err != nil {
		return nil, nil, nil, err
	}
	return s.newHTTPServer(callers, identities, grants)
}

// policyViews resolves callers through PolicyService and follows the LLM route grants until ctx ends.
func (s *EmbeddedService) policyViews(ctx context.Context, policy policypb.PolicyServiceClient, identities *identitycache.Cache) (*auth.SVIDResolver, routeGrantView, error) {
	callers, err := policyservice.SVIDResolver(policy, s.config.settings.GetAllowedServiceAccountNamespaces(), identities)
	if err != nil {
		return nil, routeGrantView{}, err
	}
	grants, err := watchRouteGrants(ctx, policy, s.config.settings.GetRouteGrants().GetPolicyNamespace(), identities)
	if err != nil {
		return nil, routeGrantView{}, err
	}
	return callers, grants, nil
}

func (s *EmbeddedService) newHTTPServer(callers *auth.SVIDResolver, identities *identitycache.Cache, grants routeGrantView) (*http.Server, *grpc.Server, func(), error) {
	handler, err := newIngressHandler(s.config, callers, identities, grants, loggerFor(s.config.settings))
	if err != nil {
		return nil, nil, nil, err
	}
	s.grants = grants
	models := make(map[string]*llmingressconfig.Model, len(s.config.settings.GetModels()))
	for _, model := range s.config.settings.GetModels() {
		models[model.GetModel()] = model
	}
	modelRule, err := auth.AnySubject(callers).AllowServiceCallers(s.config.settings.GetModelConfigServiceCallers())
	if err != nil {
		handler.transport.CloseIdleConnections()
		return nil, nil, nil, err
	}
	grpcServer, healthStatus := newModelConfigServerWithHealth(modelRule, &modelConfigService{models: models})
	tlsConfig, err := listener.TLSConfigWithServices(s.config.settings.GetRpc(), peertls.LLMIngressURI)
	if err != nil {
		handler.transport.CloseIdleConnections()
		return nil, nil, nil, err
	}
	connState, err := httptls.ConfigureServerExpiry(tlsConfig)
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
	policy policypb.PolicyServiceClient,
	identities *identitycache.Cache,
	waitForIdentity func(context.Context) error,
	shutdownTimeout time.Duration,
) error {
	callers, grants, err := s.policyViews(ctx, policy, identities)
	if err != nil {
		return err
	}
	return s.serve(ctx, callers, identities, grants, waitForIdentity, shutdownTimeout)
}

func (s *EmbeddedService) serve(
	ctx context.Context,
	callers *auth.SVIDResolver,
	identities *identitycache.Cache,
	grants routeGrantView,
	waitForIdentity func(context.Context) error,
	shutdownTimeout time.Duration,
) error {
	listener, err := net.Listen("tcp", s.ListenAddress())
	if err != nil {
		return err
	}
	defer listener.Close()
	server, grpcServer, closeIdle, err := s.newHTTPServer(callers, identities, grants)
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
	go func() { stopped <- server.ServeTLS(listener, "", "") }()
	loggerFor(s.config.settings).Info("serving authenticated model inference and configuration", "address", listener.Addr().String())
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

// GateIdentityReadiness makes this listener report NOT_SERVING until its caller's live Identity
// view has completed the first snapshot, and so have the LLM route grants of the server it built.
// Standalone ingress and the central proxy call this through Serve so readiness stays closed while
// the listener starts.
func (s *EmbeddedService) GateIdentityReadiness(ctx context.Context, current func(context.Context) error) error {
	if s.healthStatus == nil {
		return errors.New("create the LLM ingress HTTP server before gating readiness")
	}
	if s.stopHealthGate != nil {
		return errors.New("LLM ingress identity readiness is already gated")
	}
	ready := current
	if grants := s.grants; grants.health != nil {
		ready = func(ctx context.Context) error {
			if err := current(ctx); err != nil {
				return err
			}
			return grants.synced(ctx)
		}
	}
	s.stopHealthGate = identitycache.GateHealth(ctx, s.healthStatus, ready)
	return nil
}

// Shutdown closes the HTTP server and gracefully stops its native gRPC service.
func (s *EmbeddedService) Shutdown(ctx context.Context, server *http.Server, grpcServer *grpc.Server) error {
	if server == nil || grpcServer == nil {
		return errors.New("LLM ingress HTTP and gRPC servers are required")
	}
	if s.stopHealthGate != nil {
		s.stopHealthGate()
		s.stopHealthGate = nil
		s.healthStatus.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	}
	return graceful.StopAfterHTTP(ctx, server, grpcServer)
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
