package server

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	modelconfigpb "github.com/agentydragon/ducktape/agentplane/llm_ingress/v1"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	loglevelpb "github.com/agentydragon/ducktape/agentplane/proto/loglevel"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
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
	shutdownTracing, err := observability.Init(ctx, "llm-ingress")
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
	server := grpc.NewServer(append(methods.ServerOptions(10*time.Second), observability.GRPCServerOption())...)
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

// logLevel reads log_level, else the deprecated log_levels entry for `agentplane.llm_ingress`, then `root`; absent is
// INFO. CLEANUP(added 2026-12-17): read log_level alone once log_levels is reserved.
func logLevel(settings *llmingressconfig.Settings) slog.Level {
	if level := settings.GetLogLevel(); level != loglevelpb.LogLevel_LOG_LEVEL_UNSPECIFIED {
		return protosettings.SlogLevel(level)
	}
	levels := settings.GetLogLevels()
	levelName, found := levels["agentplane.llm_ingress"]
	if !found {
		levelName = levels["root"]
	}
	switch levelName {
	case "DEBUG":
		return slog.LevelDebug
	case "WARNING":
		return slog.LevelWarn
	case "ERROR":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
