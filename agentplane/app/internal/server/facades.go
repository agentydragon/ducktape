package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"connectrpc.com/connect"
	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/web_push_servicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	upstreamproxy "github.com/agentydragon/ducktape/agentplane/app/internal/upstream"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/egress/api/egress_adminpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcdeadline"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus/migrationspb"
	browseraccesspb "github.com/agentydragon/ducktape/agentplane/proto/browseraccesspb"
	threadspb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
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
				&migrationspb.MigrationService_ServiceDesc,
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
			services: []*grpc.ServiceDesc{&dispatcherpb.SessionDispatcherService_ServiceDesc, &migrationspb.MigrationService_ServiceDesc},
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
			services: []*grpc.ServiceDesc{&historypb.HistoryService_ServiceDesc, &migrationspb.MigrationService_ServiceDesc},
		},
		{
			name: "Egress", upstream: &streams.EgressHTTP, serviceURL: s.GetEgressAdminUrl(),
			timeout:  c.EgressAdminRequestTimeout(),
			tls:      peertls.ClientTLSFromConfig(s.GetEgressAdminTls()),
			services: []*grpc.ServiceDesc{&egress_adminpb.EgressAdminService_ServiceDesc},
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
			return fmt.Errorf("configure %s Connect handler: %w", service.name, err)
		}
		*service.upstream = handler
	}
	if peer := s.GetSamplerStats(); peer != nil {
		handler, err := newFacade(ctx, peer.GetTarget(), 10*time.Second, peertls.ClientTLSFromConfig(peer.GetTls()), &migrationspb.MigrationService_ServiceDesc)
		if err != nil {
			return fmt.Errorf("configure Sampler facade: %w", err)
		}
		streams.SamplerHTTP = handler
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

// Each service group shares one backend connection. Only the operator exchange
// may supply authorization metadata. Mutations must never be retried implicitly.
func newFacade(ctx context.Context, target string, timeout time.Duration, tls *peertls.ClientTLS, services ...*grpc.ServiceDesc) (streamhttp.Upstream, error) {
	if timeout < 0 {
		return nil, fmt.Errorf("unary timeout must not be negative")
	}
	credentials, err := tls.Credentials()
	if err != nil {
		return nil, err
	}
	opts := grpctracing.ClientOptions(credentials, grpc.WithDisableRetry())
	if timeout > 0 {
		opts = append(opts, grpc.WithUnaryInterceptor(rpcdeadline.UnaryTimeout(timeout)))
	}
	conn, err := grpc.NewClient(target, opts...)
	if err != nil {
		return nil, err
	}
	handlers := make(streamhttp.Upstream)
	for _, service := range services {
		if err := registerService(handlers, conn, service); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	context.AfterFunc(ctx, func() { _ = conn.Close() })
	return handlers, nil
}

func registerService(handlers streamhttp.Upstream, conn *grpc.ClientConn, service *grpc.ServiceDesc) error {
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service.ServiceName))
	if err != nil {
		return err
	}
	methods := desc.(protoreflect.ServiceDescriptor).Methods()
	for i := 0; i < methods.Len(); i++ {
		method := methods.Get(i)
		// Native-only RPCs (including host control streams) remain private unless their
		// method option explicitly grants browser access.
		if !proto.HasExtension(method.Options(), browseraccesspb.E_BrowserAccess) {
			continue
		}
		access, ok := proto.GetExtension(method.Options(), browseraccesspb.E_BrowserAccess).(browseraccesspb.BrowserAccess)
		if !ok || (access != browseraccesspb.BrowserAccess_BROWSER_ACCESS_CALLER && access != browseraccesspb.BrowserAccess_BROWSER_ACCESS_OPERATOR) {
			continue
		}
		if method.IsStreamingClient() {
			return fmt.Errorf("unsupported client stream %s", method.FullName())
		}
		procedure := "/" + service.ServiceName + "/" + string(method.Name())
		handlers[procedure] = streamhttp.ConnectProcedure{
			Forward:      upstreamproxy.NewHandlerUpstream(connectProxy(conn, procedure, method)).ForwardHTTP,
			OperatorOnly: access == browseraccesspb.BrowserAccess_BROWSER_ACCESS_OPERATOR,
		}
	}
	return nil
}

// HandlerUpstream strips browser credentials and sets the exchanged operator bearer. Registration may also carry a
// printable-ASCII User-Agent for the subscription's display label.
func backendContext(ctx context.Context, headers http.Header, forwardUserAgent bool) context.Context {
	var pairs []string
	if auth := headers.Get("Authorization"); auth != "" {
		pairs = append(pairs, "authorization", auth)
	}
	if forwardUserAgent {
		if userAgent := headers.Get("User-Agent"); userAgent != "" && validGRPCMetadataValue(userAgent) {
			pairs = append(pairs, "x-agentplane-browser-user-agent", userAgent)
		}
	}
	if len(pairs) == 0 {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, pairs...)
}

// gRPC string metadata values are ASCII. An invalid optional User-Agent must not fail registration.
func validGRPCMetadataValue(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

func connectProxy(conn grpc.ClientConnInterface, procedure string, method protoreflect.MethodDescriptor) http.Handler {
	forwardUserAgent := procedure == web_push_servicepb.WebPushService_CreatePushSubscription_FullMethodName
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
			if err := conn.Invoke(backendContext(ctx, req.Header(), forwardUserAgent), procedure, req.Msg, out); err != nil {
				return nil, httpapi.ConnectError(err)
			}
			return connect.NewResponse(out), nil
		}, options...)
	}
	return connect.NewServerStreamHandler(procedure, func(ctx context.Context, req *connect.Request[dynamicpb.Message], stream *connect.ServerStream[dynamicpb.Message]) error {
		ctx, cancel := context.WithCancel(backendContext(ctx, req.Header(), forwardUserAgent))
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
