package main

import (
	"context"
	"maps"
	"net"

	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"

	egressadminpb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_adminpb"
	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/admin"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/rules"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/agentydragon/ducktape/agentplane/postgres/probes"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// adminGRPCEnabled is whether the admin listener serves the EgressAdmin API; the standard health service
// is served either way.
func (c *config) adminGRPCEnabled() bool { return len(c.settings.GetAdminGrpcServiceCallers()) > 0 }

// adminServer serves Rules, backend administration and probes on one RPC
// listener. The caller policy remains specific to each method.
type adminServer struct {
	server  *grpc.Server
	service *admin.Service
}

func newAdminServer(
	c config,
	options admin.ServiceOptions,
	authentication *identity.Authenticator,
	index *policy.Index,
) (*adminServer, error) {
	rulesMethods := auth.Methods{
		egressrulespb.EgressRulesService_GetRules_FullMethodName: auth.AnySubject(authentication),
	}
	methods := auth.HealthMethods()
	methods[discovery.Method] = auth.AnySubject(authentication)
	maps.Copy(methods, rulesMethods)
	// The forward listener's TLS identity, admitting certificate-free TLS for probes.
	// Rules and Admin retain their separate per-method authentication policies.
	credentials := listener.ServerCredentials
	if c.adminGRPCEnabled() {
		credentials = listener.ServerCredentialsWithServices
	}
	transportCredentials, err := credentials(c.settings.GetForward(), peertls.EgressProxyURI)
	if err != nil {
		return nil, err
	}
	serverOptions := []grpc.ServerOption{grpc.Creds(transportCredentials)}
	var service *admin.Service
	if c.adminGRPCEnabled() {
		adminMethods, err := admin.Methods(c.settings.GetAdminGrpcServiceCallers())
		if err != nil {
			return nil, err
		}
		maps.Copy(methods, adminMethods)
		service = admin.NewService(options)
	}
	serverOptions = append(serverOptions, methods.ServerOptions(0)...)
	serverOptions = append(serverOptions, grpctracing.ServerOption())
	server := grpc.NewServer(serverOptions...)
	// Readiness is live policy and acknowledged admission writes; liveness is the process answering.
	healthpb.RegisterHealthServer(server, probes.NewReadiness(admin.Readiness(options.Index, options.HistoryHealth)))
	egressrulespb.RegisterEgressRulesServiceServer(server, rules.NewService(index))
	if err := discovery.Register(server, &egressrulespb.EgressRulesService_ServiceDesc); err != nil {
		return nil, err
	}
	if service != nil {
		egressadminpb.RegisterEgressAdminServiceServer(server, service)
	}
	return &adminServer{server: server, service: service}, nil
}

func (s *adminServer) Serve(socket net.Listener) error { return s.server.Serve(socket) }

func (s *adminServer) Shutdown(ctx context.Context) error {
	if s.service != nil {
		s.service.Drain()
	}
	graceful.Stop(ctx, s.server)
	return nil
}
