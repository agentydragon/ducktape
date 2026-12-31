package server

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/api/modelconfigpb"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/agentydragon/ducktape/agentplane/observability/otelsetup"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/protosettings/loglevel"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

func Run() int {
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	logger := configureLogging(c.settings)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdownTracing, err := otelsetup.Init(ctx, "llm-ingress")
	if err != nil {
		logger.Error("LLM ingress tracing setup failed", "error", err)
		return 1
	}
	err = serve(ctx, c)
	shutdownTracing()
	if err != nil {
		logger.Error("LLM ingress stopped", "error", err)
		return 1
	}
	return 0
}

func serve(ctx context.Context, c config) error {
	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, identitycache.PeerFromConfig(c.settings.GetPolicyService()), identitycache.StandardGrace)
	if err != nil {
		return err
	}
	defer stopIdentities()
	service := &EmbeddedService{config: c}
	return service.Serve(ctx, policyClient, identities, identities.WaitCurrent, 5*time.Second)
}

// newModelConfigServer serves budgets to any caller the resolver authenticates; the handler never
// reads the caller, so an Identity caller is served as a ServiceAccount one is.
func newModelConfigServer(rule auth.Rule, service modelconfigpb.ModelConfigServiceServer) *grpc.Server {
	server, _ := newModelConfigServerWithHealth(rule, service)
	return server
}

func newModelConfigServerWithHealth(
	rule auth.Rule,
	service modelconfigpb.ModelConfigServiceServer,
) (*grpc.Server, *health.Server) {
	methods := auth.HealthMethods()
	methods[modelconfigpb.ModelConfigService_GetModelConfig_FullMethodName] = rule
	server := grpc.NewServer(append(append(methods.ServerOptions(10*time.Second), grpctracing.ServerOption()), requestvalidation.ServerOptions()...)...)
	modelconfigpb.RegisterModelConfigServiceServer(server, service)
	healthStatus := health.NewServer()
	healthpb.RegisterHealthServer(server, healthStatus)
	return server, healthStatus
}

func configureLogging(settings *llmingressconfig.Settings) *slog.Logger {
	logger := loggerFor(settings)
	slog.SetDefault(logger)
	return logger
}

func loggerFor(settings *llmingressconfig.Settings) *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel(settings)}))
}

// logLevel is the configured log_level; absent is INFO.
func logLevel(settings *llmingressconfig.Settings) slog.Level {
	return loglevel.Slog(settings.GetLogLevel())
}
