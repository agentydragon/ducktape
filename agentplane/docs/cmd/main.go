// Command agentplane-docs serves Agentplane's published workflow guides.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	"github.com/agentydragon/ducktape/agentplane/docs/docsconfig"
	"github.com/agentydragon/ducktape/agentplane/docs/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/agentydragon/ducktape/agentplane/observability/otelsetup"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := execute(ctx); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("docs service stopped", "error", err)
		os.Exit(1)
	}
}

func execute(ctx context.Context) error {
	cfg := new(docsconfig.Settings)
	path := os.Getenv("AGENTPLANE_DOCS_CONFIG_FILE")
	if err := protosettings.Decode(path, cfg, cfg.ProtoReflect().Descriptor().FullName()); err != nil {
		return err
	}
	if err := protosettings.Validate(cfg); err != nil {
		return err
	}
	shutdown, err := otelsetup.Init(ctx, "agentplane-docs")
	if err != nil {
		return err
	}
	defer shutdown()
	return run(ctx, cfg)
}

func run(ctx context.Context, cfg *docsconfig.Settings) error {
	root, err := os.OpenRoot(cfg.GetGuideDirectory())
	if err != nil {
		return fmt.Errorf("open guide directory: %w", err)
	}
	defer root.Close()
	service := &rpc.Service{Root: root, MaxBytes: int64(cfg.GetMaxGuideBytes())}

	policyPeer := identitycache.PeerFromConfig(cfg.GetPolicyService())
	if err := policyPeer.Validate(peertls.DocsURI); err != nil {
		return err
	}
	policy, identities, stop, err := identitycache.Connect(ctx, policyPeer, identitycache.StandardGrace)
	if err != nil {
		return err
	}
	defer stop()
	subjects, err := policyservice.SVIDResolver(policy, cfg.GetNamespaces(), identities)
	if err != nil {
		return err
	}
	methods, err := rpc.Methods(subjects, identities, cfg.GetServiceDelegation())
	if err != nil {
		return err
	}

	creds, err := listener.ServerCredentialsWithServices(cfg.GetRpc(), peertls.DocsURI)
	if err != nil {
		return err
	}
	opts := append(methods.ServerOptions(cfg.GetRequestTimeout().AsDuration()), grpc.Creds(creds), grpctracing.ServerOption(),
		grpc.ChainUnaryInterceptor(actionstatus.Mark))
	grpcServer := grpc.NewServer(append(opts, requestvalidation.ServerOptions()...)...)
	docspb.RegisterDocsServiceServer(grpcServer, service)
	if err := discovery.Register(grpcServer, &docspb.DocsService_ServiceDesc); err != nil {
		return err
	}
	status := health.NewServer()
	healthpb.RegisterHealthServer(grpcServer, status)
	stopHealth := identitycache.GateHealth(ctx, status, identities.WaitCurrent)
	defer stopHealth()
	grpcListener, err := netlistener.Open(cfg.GetRpc().GetListenAddress())
	if err != nil {
		return err
	}
	defer grpcListener.Close()

	failed := make(chan error, 3)
	httpServer, err := serveLegacyHTTP(cfg, service, failed)
	if err != nil {
		return err
	}
	go func() { failed <- grpcServer.Serve(grpcListener) }()
	result := graceful.Wait(ctx, failed)
	status.Shutdown()
	drain, cancel := graceful.DrainContext(ctx)
	defer cancel()
	if httpServer != nil {
		return errors.Join(result, graceful.StopAfterHTTP(drain, httpServer, grpcServer))
	}
	graceful.Stop(drain, grpcServer)
	return result
}

func serveLegacyHTTP(cfg *docsconfig.Settings, service *rpc.Service, failed chan<- error) (*http.Server, error) {
	legacy := cfg.GetLegacyHttp()
	if legacy == nil {
		return nil, nil
	}
	tlsConfig, err := listener.TLSConfigWithServices(cfg.GetRpc(), peertls.DocsURI)
	if err != nil {
		return nil, err
	}
	httpListener, err := netlistener.Open(legacy.GetListenAddress())
	if err != nil {
		return nil, err
	}
	httpsListener, err := netlistener.Open(legacy.GetTlsListenAddress())
	if err != nil {
		httpListener.Close()
		return nil, err
	}
	// Both listeners share one server. Select HTTP/1.1 before either starts,
	// matching nginx's legacy listeners and avoiding implicit HTTP/2 setup.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	server := &http.Server{
		Handler: service.LegacyHTTP(), TLSConfig: tlsConfig,
		Protocols:         protocols,
		ReadHeaderTimeout: cfg.GetRequestTimeout().AsDuration(),
	}
	go func(l net.Listener) { failed <- server.Serve(l) }(httpListener)
	go func(l net.Listener) { failed <- server.ServeTLS(l, "", "") }(httpsListener)
	return server, nil
}
