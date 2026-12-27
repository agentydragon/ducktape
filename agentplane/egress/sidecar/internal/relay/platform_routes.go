package relay

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"

	"github.com/agentydragon/ducktape/agentplane/egress/sidecar/sidecarconfig"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type platformRoutes struct {
	server *grpc.Server
	listen net.Listener
	owner  *sidecar
}

type routeForwarder struct {
	conn      *grpc.ClientConn
	tokenFile string
}

type platformRouteDispatcher struct {
	calls     sync.WaitGroup
	conns     []*grpc.ClientConn
	byService map[string]*routeForwarder
}

func (s *sidecar) bindPlatformRoutes(config *sidecarconfig.PlatformRoutes) (*platformRoutes, error) {
	return s.bindPlatformRoutesWithKeepalive(config, platformKeepalive())
}

func platformKeepalive() keepalive.ClientParameters {
	return keepalive.ClientParameters{
		Time:                time.Minute,
		Timeout:             10 * time.Second,
		PermitWithoutStream: false,
	}
}

func (s *sidecar) bindPlatformRoutesWithKeepalive(
	config *sidecarconfig.PlatformRoutes,
	keepaliveParameters keepalive.ClientParameters,
) (*platformRoutes, error) {
	routes := config.GetRoutes()
	if len(routes) == 0 {
		return nil, nil
	}
	listener, err := netlistener.Open(config.GetListenAddress())
	if err != nil {
		return nil, fmt.Errorf("listen for platform routes: %w", err)
	}
	dispatcher, err := s.routing.buildPlatform(config, keepaliveParameters)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	s.platform = dispatcher
	server := grpc.NewServer(
		observability.GRPCServerOption(),
		grpc.UnknownServiceHandler(s.forward),
		grpc.ForceServerCodec(rawCodec{}),
	)
	return &platformRoutes{server: server, listen: listener, owner: s}, nil
}

func (s *routing) buildPlatform(config *sidecarconfig.PlatformRoutes, keepaliveParameters keepalive.ClientParameters) (*platformRouteDispatcher, error) {
	routes := config.GetRoutes()
	dispatcher := &platformRouteDispatcher{byService: make(map[string]*routeForwarder)}
	names := make([]string, 0, len(routes))
	for name := range routes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		route := routes[name]
		upstream := route.GetUpstream()
		clientTarget := upstream
		var tokenFile string
		var dialOptions []grpc.DialOption
		transportCredentials := credentials.TransportCredentials(insecure.NewCredentials())
		transport := route.GetTransport()
		switch {
		case transport.GetPlaintext() != nil:
			tokenFile = transport.GetPlaintext().GetTokenFile()
		case transport.GetTlsConnect() != nil:
			if s.proxyHop == nil {
				dispatcher.close()
				return nil, fmt.Errorf("platform route %q TLS CONNECT requires a proxy hop", name)
			}
			serverCredentials, err := s.proxyHop.transport.svid.ClientCredentials(transport.GetTlsConnect().GetServerUri())
			if err != nil {
				dispatcher.close()
				return nil, fmt.Errorf("configure platform route %q TLS: %w", name, err)
			}
			transportCredentials = serverCredentials
			// Keep the configured authority intact: the central proxy resolves it
			// after applying its hostname policy and destination TLS identity.
			clientTarget = "passthrough:///" + upstream
			dialOptions = append(dialOptions, grpc.WithContextDialer(func(ctx context.Context, address string) (net.Conn, error) {
				if address != upstream {
					return nil, fmt.Errorf("unexpected platform route destination %q", address)
				}
				return s.dialRouteTunnel(ctx, address)
			}))
		default:
			dispatcher.close()
			return nil, fmt.Errorf("platform route %q has no transport", name)
		}

		clientOptions := observability.GRPCClientOptions(transportCredentials,
			grpc.WithKeepaliveParams(keepaliveParameters),
		)
		clientOptions = append(clientOptions, dialOptions...)
		conn, err := grpc.NewClient(clientTarget, clientOptions...)
		if err != nil {
			dispatcher.close()
			return nil, fmt.Errorf("create upstream for platform route %q: %w", name, err)
		}
		dispatcher.conns = append(dispatcher.conns, conn)
		forwarder := &routeForwarder{conn: conn, tokenFile: tokenFile}
		for _, prefix := range route.GetServicePrefixes() {
			dispatcher.byService[prefix] = forwarder
		}
	}
	return dispatcher, nil
}

func (s *sidecar) forward(server any, workload grpc.ServerStream) error {
	s.mu.Lock()
	d := s.platform
	d.calls.Add(1)
	s.mu.Unlock()
	defer d.calls.Done()
	return d.forward(server, workload)
}

func (d *platformRouteDispatcher) close() {
	for _, conn := range d.conns {
		_ = conn.Close()
	}
}

func (d *platformRouteDispatcher) forward(server any, workload grpc.ServerStream) error {
	method, okay := grpc.MethodFromServerStream(workload)
	if !okay {
		return status.Error(codes.Internal, "gRPC method is unavailable")
	}
	separator := strings.LastIndexByte(method, '/')
	if separator <= 0 || separator == len(method)-1 {
		return status.Errorf(codes.Unimplemented, "no platform route for gRPC method %q", method)
	}
	prefix := method[:separator+1]
	if method == discovery.Method {
		services := metadata.ValueFromIncomingContext(workload.Context(), discovery.RouteHeader)
		if len(services) != 1 || strings.Contains(services[0], "/") {
			return status.Error(codes.InvalidArgument, "expected one reflection service name")
		}
		// Only the reflection method can select a configured route this way.
		// Forward the original gRPC method, never a caller-supplied method.
		prefix = "/" + services[0] + "/"
	}
	forwarder, exists := d.byService[prefix]
	if !exists {
		return status.Errorf(codes.Unimplemented, "no platform route for gRPC service %q", prefix)
	}
	return forwarder.forward(server, workload)
}

func closePlatformRoutes(routes *platformRoutes) {
	if routes == nil {
		return
	}
	if routes.server != nil {
		routes.server.Stop()
	}
	routes.owner.platform.close()
	if routes.listen != nil {
		_ = routes.listen.Close()
	}
}

func (f *routeForwarder) forward(_ any, workload grpc.ServerStream) error {
	method, okay := grpc.MethodFromServerStream(workload)
	if !okay {
		return status.Error(codes.Internal, "gRPC method is unavailable")
	}
	var token string
	if f.tokenFile != "" {
		var err error
		token, err = readToken(f.tokenFile)
		if err != nil {
			return rpcerror.Fail(workload.Context(), codes.Unavailable, "egress sidecar has no token", err)
		}
	}
	incoming, _ := metadata.FromIncomingContext(workload.Context())
	outgoing := metadata.MD{}
	for key, values := range incoming {
		if key == "authorization" || key == "proxy-authorization" || key == "x-agentplane-workload-token" ||
			strings.HasPrefix(key, ":") || strings.HasPrefix(key, "grpc-") {
			continue
		}
		outgoing[key] = append([]string(nil), values...)
	}
	if token != "" {
		outgoing.Set("authorization", "Bearer "+token)
	}

	ctx, cancel := context.WithCancel(metadata.NewOutgoingContext(workload.Context(), outgoing))
	defer cancel()
	upstream, err := f.conn.NewStream(
		ctx,
		&grpc.StreamDesc{ClientStreams: true, ServerStreams: true},
		method,
		grpc.ForceCodec(rawCodec{}),
	)
	if err != nil {
		return err
	}
	requestError := make(chan error, 1)
	go func() {
		for {
			var request []byte
			if err := workload.RecvMsg(&request); err != nil {
				if err == io.EOF {
					requestError <- upstream.CloseSend()
					return
				}
				requestError <- err
				cancel()
				return
			}
			if err := upstream.SendMsg(request); err != nil {
				requestError <- err
				cancel()
				return
			}
		}
	}()

	header, err := upstream.Header()
	if err != nil {
		workload.SetTrailer(upstream.Trailer())
		return err
	}
	if err := workload.SendHeader(header); err != nil {
		return err
	}
	for {
		var response []byte
		if err := upstream.RecvMsg(&response); err != nil {
			workload.SetTrailer(upstream.Trailer())
			if err == io.EOF {
				select {
				case requestErr := <-requestError:
					if requestErr != nil {
						return requestErr
					}
				default:
				}
				return nil
			}
			return err
		}
		if err := workload.SendMsg(response); err != nil {
			return err
		}
	}
}

func readToken(path string) (string, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(contents))
	if token == "" {
		return "", fmt.Errorf("token file %q is empty", path)
	}
	return token, nil
}
