package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"connectrpc.com/connect"
	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/web_push/web_push_servicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	upstreamproxy "github.com/agentydragon/ducktape/agentplane/app/internal/upstream"
	"github.com/agentydragon/ducktape/agentplane/egress/api/admin/egress_adminpb"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcdeadline"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	threadspb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threads/threadspb"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

// configureFacades binds each browser route to its generated RPCs and its App credential.
func configureFacades(ctx context.Context, c settings.Config, streams *streamhttp.Dependencies) error {
	s := c.Settings
	env := s.GetEnvironmentService()
	for _, service := range []struct {
		name       string
		upstream   *streamhttp.Upstream
		target     string
		serviceURL string
		timeout    time.Duration
		tls        *peertls.ClientTLS
		services   []*grpc.ServiceDesc
	}{
		{
			name: "Action Service", upstream: &streams.ActionHTTP, serviceURL: s.GetActionFederation().GetServiceUrl(),
			timeout: 10 * time.Second,
			tls:     peertls.ClientTLSFromConfig(s.GetActionsTls()),
			services: []*grpc.ServiceDesc{
				&actionpb.ActionService_ServiceDesc,
				&operator_action_servicepb.OperatorActionService_ServiceDesc,
				&web_push_servicepb.WebPushService_ServiceDesc,
			},
		},
		{
			name: "Connection Service", upstream: &streams.ConnectionHTTP, serviceURL: s.GetConnectionServiceUrl(),
			timeout:  10 * time.Second,
			tls:      peertls.ClientTLSFromConfig(s.GetConnectionServiceTls()),
			services: []*grpc.ServiceDesc{&connection_servicepb.ConnectionService_ServiceDesc},
		},
		{
			name: "Session Dispatcher", upstream: &streams.DispatcherHTTP, target: s.GetSessionDispatcherTarget(),
			timeout:  c.SessionDispatcherRequestTimeout(),
			tls:      peertls.ClientTLSFromConfig(s.GetSessionDispatcherTls()),
			services: []*grpc.ServiceDesc{&dispatcherpb.SessionDispatcher_ServiceDesc},
		},
		{
			name: "Environment Service", upstream: &streams.EnvironmentHTTP, target: env.GetTarget(),
			timeout:  c.EnvironmentServiceRequestTimeout(),
			tls:      peertls.ClientTLSFromConfig(env.GetTls()),
			services: []*grpc.ServiceDesc{&environmentpb.EnvironmentService_ServiceDesc},
		},
		{
			name: "Policy Service", upstream: &streams.PolicyHTTP, target: s.GetPolicyServiceTarget(),
			timeout:  10 * time.Second,
			tls:      peertls.ClientTLSFromConfig(s.GetPolicyServiceTls()),
			services: []*grpc.ServiceDesc{&policypb.PolicyService_ServiceDesc},
		},
		{
			name: "History Service", upstream: &streams.HistoryHTTP, target: s.GetHistoryServiceTarget(),
			timeout:  c.HistoryServiceRequestTimeout(),
			tls:      peertls.ClientTLSFromConfig(s.GetHistoryServiceTls()),
			services: []*grpc.ServiceDesc{&historypb.HistoryService_ServiceDesc},
		},
		{
			name: "Egress", upstream: &streams.EgressHTTP, serviceURL: s.GetEgressAdminUrl(),
			timeout:  c.EgressAdminRequestTimeout(),
			tls:      peertls.ClientTLSFromConfig(s.GetEgressAdminTls()),
			services: []*grpc.ServiceDesc{&egress_adminpb.EgressAdmin_ServiceDesc},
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
		handler, err := newFacade(ctx, target, service.timeout, service.tls, service.services...)
		if err != nil {
			return fmt.Errorf("configure generated %s HTTP facade: %w", service.name, err)
		}
		*service.upstream = handler
	}
	if peer := s.GetThreadService(); peer != nil {
		handler, err := newFacade(ctx, peer.GetTarget(), 20*time.Second, peertls.ClientTLSFromConfig(peer.GetTls()), &threadspb.ThreadService_ServiceDesc)
		if err != nil {
			return fmt.Errorf("configure Threads facade: %w", err)
		}
		streams.ThreadsHTTP = handler
	}
	return nil
}

type browserFacade struct {
	*upstreamproxy.HandlerUpstream
	procedures []string
}

func (f *browserFacade) ConnectProcedures() []string { return f.procedures }

// Each service group shares one backend connection. Only the operator exchange
// may supply authorization metadata. Mutations must never be retried implicitly.
func newFacade(ctx context.Context, target string, timeout time.Duration, tls *peertls.ClientTLS, services ...*grpc.ServiceDesc) (*browserFacade, error) {
	if timeout < 0 {
		return nil, fmt.Errorf("unary timeout must not be negative")
	}
	credentials, err := tls.Credentials()
	if err != nil {
		return nil, err
	}
	opts := observability.GRPCClientOptions(credentials, grpc.WithDisableRetry())
	if timeout > 0 {
		opts = append(opts, grpc.WithUnaryInterceptor(rpcdeadline.UnaryTimeout(timeout)))
	}
	conn, err := grpc.NewClient(target, opts...)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	f := &browserFacade{HandlerUpstream: upstreamproxy.NewHandlerUpstream(mux)}
	for _, service := range services {
		if err := f.registerService(mux, conn, service); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	context.AfterFunc(ctx, func() { _ = conn.Close() })
	return f, nil
}

func (f *browserFacade) registerService(mux *http.ServeMux, conn *grpc.ClientConn, service *grpc.ServiceDesc) error {
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service.ServiceName))
	if err != nil {
		return err
	}
	methods := desc.(protoreflect.ServiceDescriptor).Methods()
	for i := 0; i < methods.Len(); i++ {
		method := methods.Get(i)
		// Native-only RPCs (including host control streams) must never be browser routes.
		if !proto.HasExtension(method.Options(), annotations.E_Http) {
			continue
		}
		if method.IsStreamingClient() {
			return fmt.Errorf("unsupported client stream %s", method.FullName())
		}
		procedure := "/" + service.ServiceName + "/" + string(method.Name())
		mux.Handle("POST "+procedure, connectProxy(conn, procedure, method))
		f.procedures = append(f.procedures, procedure)
	}
	return nil
}

// HandlerUpstream strips browser credentials and sets only the exchanged operator bearer.
func backendContext(ctx context.Context, headers http.Header) context.Context {
	if auth := headers.Get("Authorization"); auth != "" {
		return metadata.AppendToOutgoingContext(ctx, "authorization", auth)
	}
	return ctx
}

func connectProxy(conn grpc.ClientConnInterface, procedure string, method protoreflect.MethodDescriptor) http.Handler {
	options := []connect.HandlerOption{
		connect.WithSchema(method),
		connect.WithRequireConnectProtocolHeader(),
		connect.WithRequestInitializer(func(_ connect.Spec, msg any) error {
			*msg.(*dynamicpb.Message) = *dynamicpb.NewMessage(method.Input())
			return nil
		}),
	}
	if !method.IsStreamingServer() {
		return connect.NewUnaryHandler(procedure, func(ctx context.Context, req *connect.Request[dynamicpb.Message]) (*connect.Response[dynamicpb.Message], error) {
			out := dynamicpb.NewMessage(method.Output())
			if err := conn.Invoke(backendContext(ctx, req.Header()), procedure, req.Msg, out); err != nil {
				return nil, httpapi.ConnectError(err)
			}
			return connect.NewResponse(out), nil
		}, options...)
	}
	return connect.NewServerStreamHandler(procedure, func(ctx context.Context, req *connect.Request[dynamicpb.Message], stream *connect.ServerStream[dynamicpb.Message]) error {
		ctx, cancel := context.WithCancel(backendContext(ctx, req.Header()))
		defer cancel()
		upstream, err := conn.NewStream(ctx, &grpc.StreamDesc{StreamName: string(method.Name()), ServerStreams: true}, procedure)
		if err != nil {
			return httpapi.ConnectError(err)
		}
		if err := upstream.SendMsg(req.Msg); err != nil && err != io.EOF {
			return httpapi.ConnectError(err)
		}
		if err := upstream.CloseSend(); err != nil {
			return httpapi.ConnectError(err)
		}
		for {
			out := dynamicpb.NewMessage(method.Output())
			if err := upstream.RecvMsg(out); err == io.EOF {
				return nil
			} else if err != nil {
				return httpapi.ConnectError(err)
			}
			if err := stream.Send(out); err != nil {
				return err
			}
		}
	}, options...)
}
