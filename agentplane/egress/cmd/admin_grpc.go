package main

import (
	"context"
	"fmt"
	"maps"
	"net"

	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"

	egressadminpb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_adminpb"
	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/admin"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/rules"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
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
	identities auth.IdentityUIDReader,
) (*adminServer, error) {
	methods := auth.HealthMethods()
	rulesCallers, err := auth.AnySubject(authentication).AllowServiceCallers([]string{peertls.ActionsURI})
	if err != nil {
		return nil, err
	}
	methods[egressrulespb.EgressRulesService_GetRules_FullMethodName] = rulesCallers
	// The Action Service reads reflection as itself to offer these APIs' Actions.
	reflection, err := auth.AnySubject(authentication).AllowServiceCallers(auth.ReflectionCallers(c.settings.GetServiceDelegation(), peertls.ActionsURI))
	if err != nil {
		return nil, err
	}
	methods[discovery.Method] = reflection
	apis := []*grpc.ServiceDesc{&egressrulespb.EgressRulesService_ServiceDesc}
	var service *admin.Service
	if c.adminGRPCEnabled() {
		adminMethods, err := admin.Methods(c.settings.GetAdminGrpcServiceCallers(), authentication)
		if err != nil {
			return nil, err
		}
		maps.Copy(methods, adminMethods)
		apis = append(apis, &egressadminpb.EgressAdminService_ServiceDesc)
		service = admin.NewService(options)
	}
	if settings := c.settings.GetServiceDelegation(); settings != nil {
		if methods, err = methods.WithConfiguredDelegation(settings, identities, apis...); err != nil {
			return nil, fmt.Errorf("configure egress service delegation: %w", err)
		}
	}
	// The forward listener's TLS identity, admitting certificate-free TLS for probes. Each method keeps its own
	// authentication policy, so a verified service certificate reaches only the methods that list its service.
	transportCredentials, err := listener.ServerCredentialsWithServices(c.settings.GetForward(), peertls.EgressProxyURI)
	if err != nil {
		return nil, err
	}
	serverOptions := append(methods.ServerOptions(0), grpc.Creds(transportCredentials), grpctracing.ServerOption(), grpc.ChainUnaryInterceptor(actionstatus.Mark))
	server := grpc.NewServer(append(serverOptions, requestvalidation.ServerOptions()...)...)
	// Readiness is live policy and acknowledged admission writes; liveness is the process answering.
	healthpb.RegisterHealthServer(server, probes.NewReadiness(admin.Readiness(options.Index, options.HistoryHealth)))
	egressrulespb.RegisterEgressRulesServiceServer(server, rules.NewService(index))
	if service != nil {
		egressadminpb.RegisterEgressAdminServiceServer(server, service)
	}
	if err := discovery.Register(server, apis...); err != nil {
		return nil, err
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
