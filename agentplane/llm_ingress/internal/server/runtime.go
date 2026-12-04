package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/kubeclient"
	modelconfigpb "github.com/agentydragon/ducktape/agentplane/llm_ingress/v1"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/workloadclient"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"k8s.io/client-go/rest"
)

func Run() int {
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	logger := configureLogging(c.LogLevels)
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
	kubeConfig, err := kubernetesConfig(c)
	if err != nil {
		return err
	}
	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, c.PolicyService, identitycache.StandardGrace)
	if err != nil {
		return err
	}
	defer stopIdentities()
	callers, err := workloadclient.SVIDResolver(c.ResolveWorkloadsViaPolicyService, policyClient, kubeConfig, c.AllowedServiceAccountNamespaces, identities)
	if err != nil {
		return err
	}
	service := &EmbeddedService{config: c}
	return service.serve(ctx, callers, identities, identities.WaitCurrent, 5*time.Second)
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

func kubernetesConfig(c config) (*rest.Config, error) {
	kubeconfig, err := kubeclient.Config(c.Kubeconfig)
	if err != nil {
		return nil, errors.New("could not load Kubernetes client configuration")
	}
	kubeconfig.ContentType = "application/json"
	kubeconfig.AcceptContentTypes = "application/json"
	return kubeconfig, nil
}

func configureLogging(levels map[string]string) *slog.Logger {
	logger := loggerFor(levels)
	slog.SetDefault(logger)
	return logger
}

func loggerFor(levels map[string]string) *slog.Logger {
	levelName, found := levels["agentplane.llm_ingress"]
	if !found {
		levelName, found = levels["root"]
	}
	level := slog.LevelInfo
	if found {
		switch levelName {
		case "DEBUG":
			level = slog.LevelDebug
		case "WARNING":
			level = slog.LevelWarn
		case "ERROR":
			level = slog.LevelError
		}
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}
