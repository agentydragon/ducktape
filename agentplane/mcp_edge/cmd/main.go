// Command mcp-edge serves external MCP Connections and OAuth independently of the Action Service.
// The Action Service remains the authority over Actions and their policy; this process owns the external grants.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/client/directtools"
	"google.golang.org/grpc/credentials"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/linkage_servicepb"
	"github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/actionclient"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/admission"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/authserver"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/connections"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/mcpserver"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/migrations"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/probes"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/servicecmd"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

func openDatabase(ctx context.Context, c config) (*sql.DB, error) {
	maxOpen, maxIdle := postgres.PoolLimits(c.settings.GetDatabasePool())
	db, err := postgres.Open(ctx, c.databaseURL, maxOpen, maxIdle)
	if err != nil {
		return nil, fmt.Errorf("MCP edge PostgreSQL unavailable: %w", err)
	}
	return db, nil
}

func run(ctx context.Context, c config) error {
	if err := migrate.Run(ctx, c.databaseURL, migrations.Up); err != nil {
		return err
	}
	rpcTLSListener, err := net.Listen("tcp", c.settings.GetRpc().GetListenAddress())
	if err != nil {
		return fmt.Errorf("TLS gRPC listener: %w", err)
	}
	defer rpcTLSListener.Close()
	httpListener, err := net.Listen("tcp", c.httpAddress())
	if err != nil {
		return fmt.Errorf("HTTP listener: %w", err)
	}
	defer httpListener.Close()
	return serve(ctx, c, rpcTLSListener, httpListener)
}

// serve answers mTLS gRPC on rpcTLSListener and HTTP (/mcp, OAuth, health and metrics) on httpListener
// until ctx ends or a listener fails.
func serve(ctx context.Context, c config, rpcTLSListener, httpListener net.Listener) error {
	db, err := openDatabase(ctx, c)
	if err != nil {
		return err
	}
	defer db.Close()
	hub, err := wakeups.Listen(ctx, c.databaseURL, connections.UpdatesChannel)
	if err != nil {
		return fmt.Errorf("MCP edge PostgreSQL listener unavailable: %w", err)
	}
	defer hub.Close()
	identities, stopIdentities, err := startIdentities(ctx, c)
	if err != nil {
		return err
	}
	defer stopIdentities()
	operators, err := operator.NewVerifier(operator.SettingsFromConfig(c.settings.GetOperatorOidc()))
	if err != nil {
		return err
	}
	claimer, stopClaims, err := startClaims(c)
	if err != nil {
		return err
	}
	defer stopClaims()
	connectionStore := connections.NewStore(db, identities, identities, claimer)
	if c.identityClaimsEnabled() {
		syncing, stopSync := context.WithCancel(ctx)
		synced := make(chan struct{})
		go func() {
			defer close(synced)
			connectionStore.RunClaimSync(syncing, c.claimSyncPeriod())
		}()
		defer func() { stopSync(); <-synced }()
	}
	newGRPCServer := func(gate *admission.Gate, options ...grpc.ServerOption) *grpc.Server {
		options = append(options, grpctracing.ServerOption(),
			grpc.ChainUnaryInterceptor(gate.UnaryInterceptor), grpc.ChainStreamInterceptor(gate.StreamInterceptor))
		return grpc.NewServer(append(options, requestvalidation.ServerOptions()...)...)
	}
	// A replica whose Identity view has not listed refuses every caller as UNAVAILABLE, so it is not ready.
	health := probes.New(db, hub, probes.Dependency{Name: "identity view", Ready: identities.ready})
	gate := admission.NewGate(operators, c.settings.GetOperatorServices())
	credentials, err := listener.ServerCredentialsWithServices(c.settings.GetRpc(), peertls.MCPEdgeURI)
	if err != nil {
		return fmt.Errorf("configure TLS gRPC listener: %w", err)
	}
	tlsServer := newGRPCServer(gate, grpc.Creds(credentials))
	healthpb.RegisterHealthServer(tlsServer, health)
	connectionAPI := connections.NewService(connectionStore, gate, hub)
	connectionAPI.WatchWriteTimeout = c.settings.GetWatchWriteTimeout().AsDuration()
	connection_servicepb.RegisterConnectionServiceServer(tlsServer, connectionAPI)
	routes := http.NewServeMux()
	routes.Handle("GET /healthz", healthHTTPHandler(health, probes.LivenessService))
	routes.Handle("GET /readyz", healthHTTPHandler(health, ""))
	routes.Handle("/metrics", promhttp.Handler())
	// This public document is owned by Actions; the edge supplies only its HTTP presentation.
	actionsCredentials, err := peertls.ClientTLSFromConfig(c.settings.GetActionsTls()).Credentials()
	if err != nil {
		return err
	}
	metadataConnection, err := grpc.NewClient(c.settings.GetActionsTarget(), grpctracing.ClientOptions(actionsCredentials)...)
	if err != nil {
		return fmt.Errorf("configure Action client metadata: %w", err)
	}
	defer metadataConnection.Close()
	routes.Handle("GET "+actionclient.ClientMetadataPath, actionclient.MetadataHandler(linkage_servicepb.NewLinkageServiceClient(metadataConnection)))
	if c.oauth != nil {
		connection, err := mountOAuth(ctx, routes, c, db, connectionStore)
		if err != nil {
			return err
		}
		defer connection.Close()
	}
	server := &http.Server{Handler: observability.HTTPHandler(routes), ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 2)
	go func() { failed <- fmt.Errorf("HTTP listener: %w", server.Serve(httpListener)) }()
	go func() { failed <- fmt.Errorf("TLS gRPC listener: %w", tlsServer.Serve(rpcTLSListener)) }()
	result := graceful.Wait(ctx, failed)
	health.Drain()
	gate.Drain()
	stopped, cancel := graceful.DrainContext(ctx)
	defer cancel()
	_ = graceful.StopAfterHTTP(stopped, server, tlsServer)
	return result
}

func mountOAuth(ctx context.Context, routes *http.ServeMux, c config, db *sql.DB, connectionStore *connections.Store) (*grpc.ClientConn, error) {
	o := c.oauth
	secret, err := os.ReadFile(o.GetUpstreamClientSecretFile())
	if err != nil {
		return nil, errors.New("reading oauth.upstream_client_secret_file failed")
	}
	if strings.TrimSpace(string(secret)) == "" {
		return nil, errors.New("oauth upstream client secret is empty")
	}
	authority, err := authserver.New(ctx, authserver.Config{
		Issuer: o.GetBaseUrl(), ConsentURL: o.GetIntegrationAppUrl(),
		UpstreamIssuer: o.GetUpstreamIssuer(), UpstreamClientID: o.GetUpstreamClientId(),
		UpstreamClientSecret: strings.TrimSpace(string(secret)), UpstreamSubject: o.GetUpstreamSubject(),
		Approver:        connections.Operator{Issuer: o.GetApprovingOperator().GetIssuer(), Subject: o.GetApprovingOperator().GetSubject()},
		DocumentClient:  authserver.NewDocumentClient(c.clientMetadataTimeout()),
		UpstreamTimeout: c.upstreamTimeout(),
	}, db, connectionStore)
	if err != nil {
		return nil, fmt.Errorf("starting external MCP authorization: %w", err)
	}
	client := actionclient.Config{
		ResolveGrant: func(ctx context.Context, bearer string) (*connections.ResolvedGrant, error) {
			info, err := authority.VerifyConnectionBearer(ctx, bearer)
			if err != nil {
				return nil, err
			}
			return &info.Grant, nil
		},
		Logger: slog.Default(),
	}
	connection, err := client.Dial(c.settings.GetActionsTarget(), 30*time.Second, peertls.ClientTLSFromConfig(c.settings.GetActionsTls()))
	if err != nil {
		return nil, err
	}
	var docsPeer *peertlsconfig.ToolPeer
	var reflectionPeers []*peertlsconfig.ToolPeer
	for _, peer := range c.settings.GetToolPeers() {
		if peer.GetService() != docspb.DocsService_ServiceDesc.ServiceName {
			reflectionPeers = append(reflectionPeers, peer)
			continue
		}
		if docsPeer != nil {
			_ = connection.Close()
			return nil, errors.New("multiple DocsService tool peers")
		}
		docsPeer = peer
	}
	if docsPeer == nil || docsPeer.GetServerUri() != peertls.DocsURI {
		_ = connection.Close()
		return nil, errors.New("MCP requires a DocsService tool peer with the Docs SVID")
	}
	docsTLS := peertls.ClientTLSFromConfig(c.settings.GetActionsTls())
	docsTLS.ServerURI = peertls.DocsURI
	docsConnection, err := svidclient.Dial(docsPeer.GetTarget(), c.docsTimeout(), docsTLS)
	if err != nil {
		_ = connection.Close()
		return nil, fmt.Errorf("dial DocsService: %w", err)
	}
	context.AfterFunc(ctx, func() { _ = docsConnection.Close() })
	var reflected *directtools.Hosts
	if len(reflectionPeers) > 0 {
		reflected, err = directtools.Open(ctx, reflectionPeers, func(uri string) (credentials.TransportCredentials, error) {
			tls := peertls.ClientTLSFromConfig(c.settings.GetActionsTls())
			tls.ServerURI = uri
			return tls.Credentials()
		})
		if err != nil {
			_ = connection.Close()
			_ = docsConnection.Close()
			return nil, err
		}
		context.AfterFunc(ctx, reflected.Close)
	}
	mcp := mcpserver.NewHandler(action_servicepb.NewActionServiceClient(connection), authority.VerifyBearer, mcpserver.Options{
		Reflected: reflected, ToolContext: client.ToolContext,
		MaxWaitSeconds: c.maxWait().Seconds(), DirectWaitSeconds: c.directWait().Seconds(),
		Docs:                docspb.NewDocsServiceClient(docsConnection),
		ToolListTimeout:     c.settings.GetToolListTimeout().AsDuration(),
		ResourceMetadataURL: authority.ResourceMetadataURL(), Logger: slog.Default(),
	})
	routes.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bearer, _ := auth.BearerToken(r.Header.Values("Authorization"))
		mcp.ServeHTTP(w, r.WithContext(actionclient.WithBearer(r.Context(), bearer)))
	}))
	routes.Handle("/", authority.Handler())
	return connection, nil
}

func main() {
	servicecmd.Command[config]{
		Name: "MCP edge", TelemetryName: "mcp-edge",
		DatabaseURLEnv: databaseURLEnv, Up: migrations.Up,
		Load: loadConfig, Run: run,
	}.Main()
}
