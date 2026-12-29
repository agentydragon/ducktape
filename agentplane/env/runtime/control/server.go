package control

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	environmentruntimetransport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	environmentruntimestatepb "github.com/agentydragon/ducktape/agentplane/proto/environmentruntimestatepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	grpc_health_v1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const (
	EnvironmentMetadata       = "agentplane-environment-uid"
	legacyEnvironmentMetadata = "agentplane-sandbox-uid"
	IncarnationMetadata       = "agentplane-incarnation-uid"
	BootMetadata              = "agentplane-environment-runtime-boot-id"

	forwardHeartbeatInterval = 10 * time.Second
	forwardWriteTimeout      = 10 * time.Second
)

type Config struct {
	Interceptor    grpc.UnaryServerInterceptor
	EnvironmentUID string
	BootID         string
	ListenAddress  string
	Security       *environmentruntimetransport.OpenedSecurity

	IsClosing        func() bool
	AdoptIncarnation func(context.Context, string) error
	Facts            func() (*environmentruntimestatepb.EnvironmentRuntimeFacts, error)
	Changes          func() <-chan struct{}
}

type watch struct {
	ctx            context.Context
	cancel         context.CancelFunc
	environmentUID string
	incarnationUID string
}

// incarnation is the Runtime workload incarnation the Environment Controller bound. It is bound once per
// process and never revoked.
type incarnation struct {
	environmentUID string
	incarnationUID string
}

// Authorization is an opaque admission fence for the Controller-bound Runtime
// incarnation. Observer lifetimes do not revoke it.
type Authorization struct {
	server   *Server
	identity *incarnation
}

func (a *Authorization) EnvironmentUID() string { return a.identity.environmentUID }

func (a *Authorization) IncarnationUID() string { return a.identity.incarnationUID }

type Server struct {
	environmentruntimepb.EnvironmentRuntimeServer

	resources   resourceSampler
	config      Config
	harnessHost harnesshostpb.HarnessHostServer

	adoptionMu          sync.Mutex
	mu                  sync.RWMutex
	boundIncarnationUID string
	identity            *incarnation
}

func New(config Config, backend environmentruntimepb.EnvironmentRuntimeServer, host harnesshostpb.HarnessHostServer) *Server {
	return &Server{config: config, EnvironmentRuntimeServer: backend, harnessHost: host}
}

// Listen opens the configured authenticated control listener and registers the
// Environment Runtime, HarnessHost, executor stream, and standard gRPC health services.
func (s *Server) Listen(executor executorpb.ExecutorServer) (net.Listener, *grpc.Server, error) {
	transportCredentials, err := s.config.Security.ServerCredentials(environmentruntimetransport.RuntimeProxyURI, environmentruntimetransport.EnvironmentControllerURI, environmentruntimetransport.ControlPlaneObserverURI)
	if err != nil {
		return nil, nil, err
	}
	listener, err := net.Listen("tcp", s.config.ListenAddress)
	if err != nil {
		return nil, nil, err
	}
	server := grpc.NewServer(
		grpc.Creds(transportCredentials),
		grpctracing.ServerOption(),
		grpc.UnaryInterceptor(func(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
			if strings.HasPrefix(info.FullMethod, "/grpc.health.v1.Health/") {
				return handler(ctx, request)
			}
			if _, err := s.Authorize(ctx); err != nil {
				return nil, err
			}
			if s.config.Interceptor != nil {
				return s.config.Interceptor(ctx, request, info, handler)
			}
			return handler(ctx, request)
		}),
	)
	healthServer := health.NewServer()
	healthServer.SetServingStatus("", grpc_health_v1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus(environmentruntimepb.EnvironmentRuntime_ServiceDesc.ServiceName, grpc_health_v1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus(harnesshostpb.HarnessHost_ServiceDesc.ServiceName, grpc_health_v1.HealthCheckResponse_SERVING)
	healthServer.SetServingStatus(executorpb.Executor_ServiceDesc.ServiceName, grpc_health_v1.HealthCheckResponse_SERVING)
	grpc_health_v1.RegisterHealthServer(server, healthServer)
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, s)
	harnesshostpb.RegisterHarnessHostServer(server, s.harnessHost)
	executorpb.RegisterExecutorServer(server, executor)
	return listener, server, nil
}

func (s *Server) directWatchContext(req *environmentruntimepb.WatchStateRequest, parent context.Context) (*watch, error) {
	if req == nil || req.EnvironmentUid == "" || req.IncarnationUid == "" {
		return nil, status.Error(codes.InvalidArgument, "environment UID and incarnation UID are required")
	}
	if req.EnvironmentUid != s.config.EnvironmentUID {
		return nil, status.Error(codes.PermissionDenied, "watch request names another Environment")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.identity == nil {
		return nil, status.Error(codes.Unavailable, "Environment Controller has not bound the Runtime incarnation")
	}
	if req.IncarnationUid != s.boundIncarnationUID {
		return nil, status.Error(codes.FailedPrecondition, "Gateway watch cannot replace the Runtime incarnation")
	}
	ctx, cancel := context.WithCancel(parent)
	return &watch{ctx: ctx, cancel: cancel, environmentUID: req.EnvironmentUid, incarnationUID: req.IncarnationUid}, nil
}

// Authorize checks the authenticated peer and fencing metadata for a direct
// control RPC or executor stream.
func (s *Server) Authorize(ctx context.Context) (*Authorization, error) {
	if err := s.authorizeProxyPeer(ctx); err != nil {
		return nil, err
	}
	values, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "Environment Runtime control metadata is required")
	}
	value := func(name string) (string, bool) {
		return oneMetadataValue(values.Get(name))
	}
	environmentUID, environmentOK := environmentMetadataValue(values)
	incarnationUID, incarnationOK := value(IncarnationMetadata)
	bootID, bootOK := value(BootMetadata)
	if !environmentOK || !incarnationOK || !bootOK {
		return nil, status.Error(codes.Unauthenticated, "Environment Runtime control metadata is incomplete or invalid")
	}
	if environmentUID != s.config.EnvironmentUID {
		return nil, status.Error(codes.PermissionDenied, "Environment Runtime control metadata names another Environment")
	}
	if s.config.IsClosing() {
		return nil, status.Error(codes.Unavailable, "Environment Runtime is closing")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	current := s.identity
	if current == nil || current.environmentUID != environmentUID ||
		current.incarnationUID != incarnationUID || bootID != s.config.BootID {
		// A process restart can leave a caller briefly holding the previous boot's
		// connection. Reject before admission with a retryable status.
		return nil, status.Error(codes.Unavailable, "Environment Runtime control call does not match the current incarnation and boot ID")
	}
	return &Authorization{server: s, identity: current}, nil
}

// Validate rejects an authorization that no longer belongs to this Runtime incarnation.
func (s *Server) Validate(authorization *Authorization) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.validateLocked(authorization)
}

// Admit keeps the authorized incarnation current until the short admission callback finishes.
func (s *Server) Admit(ctx context.Context, admit func(*Authorization) error) error {
	authorization, err := s.Authorize(ctx)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.validateLocked(authorization); err != nil {
		return rpcerror.Fail(ctx, codes.Unavailable, "Environment Runtime control call does not match the current incarnation", err)
	}
	return admit(authorization)
}

func (s *Server) validateLocked(authorization *Authorization) error {
	if authorization == nil || authorization.server != s || authorization.identity == nil ||
		s.identity != authorization.identity {
		return status.Error(codes.Aborted, "control authorization belongs to a stale Runtime incarnation")
	}
	return nil
}

func (s *Server) authorizeProxyPeer(ctx context.Context) error {
	if err := s.config.Security.AuthorizePeer(ctx, environmentruntimetransport.RuntimeProxyURI); err != nil {
		return status.Error(codes.Unauthenticated, "Runtime control peer is not an admitted Runtime proxy")
	}
	return nil
}

// Require the Environment UID. Proxies still sending both headers for older
// Runtimes must never supply ambiguous fencing metadata.
func environmentMetadataValue(md metadata.MD) (string, bool) {
	uid, ok := oneMetadataValue(md[EnvironmentMetadata])
	legacy, old := md[legacyEnvironmentMetadata]
	if !old {
		return uid, ok
	}
	previous, valid := oneMetadataValue(legacy)
	return uid, ok && valid && uid == previous
}

func oneMetadataValue(values []string) (string, bool) {
	if len(values) != 1 || values[0] == "" {
		return "", false
	}
	return values[0], true
}

func (s *Server) WatchState(
	request *environmentruntimepb.WatchStateRequest,
	server grpc.ServerStreamingServer[environmentruntimepb.WatchStateResponse],
) error {
	if request == nil {
		return status.Error(codes.InvalidArgument, "watch request is required")
	}
	authorize := s.authorizeProxyPeer
	if request.ObserveOnly {
		authorize = s.authorizeControllerPeer
	}
	if err := authorize(server.Context()); err != nil {
		return err
	}
	var current *watch
	var err error
	if request.ObserveOnly {
		current, err = s.passiveWatchContext(request, server.Context())
	} else {
		current, err = s.directWatchContext(request, server.Context())
	}
	if err != nil {
		return err
	}
	defer current.cancel()
	if request.ObserveOnly {
		if err := s.bindControllerWatch(current); err != nil {
			return err
		}
	}
	return s.forwardWatchState(
		current.ctx, authorize,
		func() (*environmentruntimepb.WatchStateResponse, error) {
			if err := s.validatePassiveWatch(current); err != nil {
				return nil, err
			}
			facts, err := s.config.Facts()
			if err != nil {
				return nil, err
			}
			var resources *environmentruntimepb.RuntimeResources
			if request.IncludeResources && !request.ObserveOnly {
				resources = s.resources.latest()
			}
			return &environmentruntimepb.WatchStateResponse{
				Resources:      resources,
				EnvironmentUid: current.environmentUID, IncarnationUid: current.incarnationUID,
				EnvironmentRuntimeBootId: s.config.BootID, Facts: facts,
			}, nil
		},
		server.Send,
	)
}

// Passive watches own only their stream context. In particular, finishing one
// cannot cancel incarnation-bound admission or Executor work.
func (s *Server) passiveWatchContext(req *environmentruntimepb.WatchStateRequest, parent context.Context) (*watch, error) {
	if req.EnvironmentUid == "" || req.IncarnationUid == "" {
		return nil, status.Error(codes.InvalidArgument, "observe-only watch requires environment UID and incarnation UID")
	}
	if req.EnvironmentUid != s.config.EnvironmentUID {
		return nil, status.Error(codes.PermissionDenied, "watch request names another Environment")
	}
	ctx, cancel := context.WithCancel(parent)
	return &watch{ctx: ctx, cancel: cancel, environmentUID: req.EnvironmentUid, incarnationUID: req.IncarnationUid}, nil
}

func (s *Server) authorizeControllerPeer(ctx context.Context) error {
	if s.config.Security.AuthorizePeer(ctx, environmentruntimetransport.ControlPlaneObserverURI) != nil &&
		s.config.Security.AuthorizePeer(ctx, environmentruntimetransport.EnvironmentControllerURI) != nil {
		return status.Error(codes.Unauthenticated, "observe-only peer is not authenticated as the Environment Controller")
	}
	return nil
}

func (s *Server) validatePassiveWatch(current *watch) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.boundIncarnationUID != "" && s.boundIncarnationUID != current.incarnationUID {
		return status.Error(codes.FailedPrecondition, "watch cannot replace the Runtime incarnation")
	}
	return nil
}

func (s *Server) bindControllerWatch(current *watch) error {
	// Only the authenticated Controller names this process's workload incarnation.
	// Reserve it before the lifecycle callback: an uncertain adoption cannot let a
	// delayed observer restore another UID. Reconnect may settle only the same UID.
	s.adoptionMu.Lock()
	defer s.adoptionMu.Unlock()
	if err := current.ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	if err := s.validatePassiveWatch(current); err != nil {
		return err
	}
	s.mu.Lock()
	s.boundIncarnationUID = current.incarnationUID
	s.mu.Unlock()
	if err := s.config.AdoptIncarnation(current.ctx, current.incarnationUID); err != nil {
		return err
	}
	s.mu.Lock()
	if s.identity == nil {
		// Observer loss and another Gateway replica do not end identity-bound work.
		// The caller stream and Runtime lifecycle retain their own cancellation.
		s.identity = &incarnation{environmentUID: current.environmentUID, incarnationUID: current.incarnationUID}
	}
	s.mu.Unlock()
	if err := current.ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	return nil
}

func (s *Server) forwardWatchState(
	ctx context.Context,
	authorize func(context.Context) error,
	response func() (*environmentruntimepb.WatchStateResponse, error),
	send func(*environmentruntimepb.WatchStateResponse) error,
) error {
	ticker := time.NewTicker(forwardHeartbeatInterval)
	defer ticker.Stop()
	var lastResponse *environmentruntimepb.WatchStateResponse
	var lastStage sessionpb.QuiesceStage
	stageSeen := false
	forceHeartbeat := true
	for {
		if err := authorize(ctx); err != nil {
			return err
		}
		changed := s.config.Changes()
		current, err := response()
		if err != nil {
			return err
		}
		stage := current.GetFacts().GetQuiesceStage()
		if !stageSeen || stage != lastStage {
			stageSeen = true
			lastStage = stage
			if stageName, ok := quiesceStageName(stage); ok {
				recordQuiesceStage(ctx, stageName)
				trace.SpanFromContext(ctx).AddEvent(
					"agentplane.environment_runtime.quiesce_stage",
					trace.WithAttributes(attribute.String("agentplane.environment_runtime.quiesce.stage", stageName)),
				)
			}
		}
		if forceHeartbeat || lastResponse == nil || !proto.Equal(lastResponse, current) {
			if err := streaming.SendWithin(ctx, forwardWriteTimeout, send, current); err != nil {
				if errors.Is(err, streaming.ErrSendTimeout) {
					return status.Error(codes.DeadlineExceeded, "Environment Runtime state write timed out")
				}
				return err
			}
			lastResponse = current
			forceHeartbeat = false
		}
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-changed:
		case <-ticker.C:
			forceHeartbeat = true
		}
	}
}

func quiesceStageName(stage sessionpb.QuiesceStage) (string, bool) {
	switch stage {
	case sessionpb.QuiesceStage_QUIESCE_STAGE_UNSPECIFIED:
		return "none", true
	case sessionpb.QuiesceStage_QUIESCE_STAGE_DRAINING:
		return "draining", true
	case sessionpb.QuiesceStage_QUIESCE_STAGE_FLUSHING:
		return "flushing", true
	case sessionpb.QuiesceStage_QUIESCE_STAGE_QUIESCED:
		return "quiesced", true
	default:
		return "", false
	}
}

func recordQuiesceStage(ctx context.Context, stage string) {
	_, span := observability.Start(ctx, "agentplane.environment_runtime.quiesce_stage")
	span.SetAttributes(attribute.String("agentplane.environment_runtime.quiesce.stage", stage))
	span.End()
}

var _ environmentruntimepb.EnvironmentRuntimeServer = (*Server)(nil)
