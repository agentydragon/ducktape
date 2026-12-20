package server

import (
	"context"
	"fmt"
	"net/http"
	"time"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/web_push/web_push_servicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	upstreamproxy "github.com/agentydragon/ducktape/agentplane/app/internal/upstream"
	"github.com/agentydragon/ducktape/agentplane/egress/api/admin/egress_adminpb"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/facade"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	threadspb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threads/threadspb"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"
)

// configureFacades binds each browser route to its generated RPCs and its App credential.
func configureFacades(ctx context.Context, c settings.Config, streams *streamhttp.Dependencies) error {
	s := c.Settings
	env := s.GetEnvironmentService()
	for _, service := range []struct {
		name          string
		upstream      *streamhttp.Upstream
		target        string
		serviceURL    string
		timeout       time.Duration
		options       facade.HandlerOptions
		registrations []facade.Registration
	}{
		{
			name: "Action Service", upstream: &streams.ActionHTTP, serviceURL: s.GetActionFederation().GetServiceUrl(),
			timeout: 10 * time.Second,
			options: facade.HandlerOptions{TLS: peertls.ClientTLSFromConfig(s.GetActionsTls())},
			registrations: []facade.Registration{
				actionpb.RegisterActionServiceHandlerFromEndpoint,
				operator_action_servicepb.RegisterOperatorActionServiceHandlerFromEndpoint,
				web_push_servicepb.RegisterWebPushServiceHandlerFromEndpoint,
			},
		},
		{
			name: "Connection Service", upstream: &streams.ConnectionHTTP, serviceURL: s.GetConnectionServiceUrl(),
			timeout:       10 * time.Second,
			options:       facade.HandlerOptions{TLS: peertls.ClientTLSFromConfig(s.GetConnectionServiceTls())},
			registrations: []facade.Registration{connection_servicepb.RegisterConnectionServiceHandlerFromEndpoint},
		},
		{
			name: "Session Dispatcher", upstream: &streams.DispatcherHTTP, target: s.GetSessionDispatcherTarget(),
			timeout:       c.SessionDispatcherRequestTimeout(),
			options:       facade.HandlerOptions{TLS: peertls.ClientTLSFromConfig(s.GetSessionDispatcherTls())},
			registrations: []facade.Registration{withConnect(registerDispatcher)},
		},
		{
			name: "Environment Service", upstream: &streams.EnvironmentHTTP, target: env.GetTarget(),
			timeout:       c.EnvironmentServiceRequestTimeout(),
			options:       facade.HandlerOptions{TLS: peertls.ClientTLSFromConfig(env.GetTls())},
			registrations: []facade.Registration{withConnect(registerEnvironments)},
		},
		{
			name: "Policy Service", upstream: &streams.PolicyHTTP, target: s.GetPolicyServiceTarget(),
			timeout:       10 * time.Second,
			options:       facade.HandlerOptions{TLS: peertls.ClientTLSFromConfig(s.GetPolicyServiceTls())},
			registrations: []facade.Registration{policypb.RegisterPolicyServiceHandlerFromEndpoint},
		},
		{
			name: "History Service", upstream: &streams.HistoryHTTP, target: s.GetHistoryServiceTarget(),
			timeout:       c.HistoryServiceRequestTimeout(),
			options:       facade.HandlerOptions{TLS: peertls.ClientTLSFromConfig(s.GetHistoryServiceTls())},
			registrations: []facade.Registration{historypb.RegisterHistoryServiceHandlerFromEndpoint},
		},
		{
			name: "Egress", upstream: &streams.EgressHTTP, serviceURL: s.GetEgressAdminUrl(),
			timeout:       c.EgressAdminRequestTimeout(),
			options:       facade.HandlerOptions{TLS: peertls.ClientTLSFromConfig(s.GetEgressAdminTls())},
			registrations: []facade.Registration{egress_adminpb.RegisterEgressAdminHandlerFromEndpoint},
		},
	} {
		target := service.target
		if service.serviceURL != "" {
			var err error
			target, err = grpcTargetFromHTTPURL(service.serviceURL)
			if err != nil {
				return fmt.Errorf("configure %s gRPC client: %w", service.name, err)
			}
		}
		handler, err := facade.NewHandlerWithOptions(ctx, target, service.timeout, service.options, service.registrations...)
		if err != nil {
			return fmt.Errorf("configure generated %s HTTP facade: %w", service.name, err)
		}
		*service.upstream = upstreamproxy.NewHandlerUpstream(handler)
	}
	if peer := s.GetThreadService(); peer != nil {
		handler, err := facade.NewHandlerWithOptions(ctx, peer.GetTarget(), 20*time.Second, facade.HandlerOptions{TLS: peertls.ClientTLSFromConfig(peer.GetTls())}, threadspb.RegisterThreadServiceHandlerFromEndpoint)
		if err != nil {
			return fmt.Errorf("configure Threads facade: %w", err)
		}
		streams.ThreadsHTTP = upstreamproxy.NewHandlerUpstream(handler)
	}
	return nil
}

// Share the gateway's App SVID, unary deadline and connection between both browser transports.
func withConnect(register func(context.Context, *runtime.ServeMux, grpc.ClientConnInterface) error) facade.Registration {
	return func(ctx context.Context, mux *runtime.ServeMux, target string, opts []grpc.DialOption) error {
		conn, err := grpc.NewClient(target, opts...)
		if err != nil {
			return err
		}
		context.AfterFunc(ctx, func() { _ = conn.Close() })
		return register(ctx, mux, conn)
	}
}

func registerDispatcher(ctx context.Context, mux *runtime.ServeMux, conn grpc.ClientConnInterface) error {
	client := dispatcherpb.NewSessionDispatcherClient(conn)
	if err := dispatcherpb.RegisterSessionDispatcherHandlerClient(ctx, mux, client); err != nil {
		return err
	}
	return registerUnary(mux, dispatcherpb.SessionDispatcher_ListSessionDispatches_FullMethodName, client.ListSessionDispatches)
}

func registerEnvironments(ctx context.Context, mux *runtime.ServeMux, conn grpc.ClientConnInterface) error {
	client := environmentpb.NewEnvironmentServiceClient(conn)
	if err := environmentpb.RegisterEnvironmentServiceHandlerClient(ctx, mux, client); err != nil {
		return err
	}
	if err := registerUnary(mux, environmentpb.EnvironmentService_ListVolumes_FullMethodName, client.ListVolumes); err != nil {
		return err
	}
	if err := registerUnary(mux, environmentpb.EnvironmentService_CreateVolume_FullMethodName, client.CreateVolume); err != nil {
		return err
	}
	return registerUnary(mux, environmentpb.EnvironmentService_DeleteVolume_FullMethodName, client.DeleteVolume)
}

func registerUnary[Req, Res any](mux *runtime.ServeMux, procedure string, call func(context.Context, *Req, ...grpc.CallOption) (*Res, error)) error {
	handler := httpapi.ConnectUnary(procedure, func(ctx context.Context, req *Req) (*Res, error) {
		return call(ctx, req)
	})
	return mux.HandlePath(http.MethodPost, procedure, func(w http.ResponseWriter, r *http.Request, _ map[string]string) {
		handler.ServeHTTP(w, r)
	})
}
