package relay

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/sidecar/sidecarconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestBindPlatformRoutesWithoutRoutesDoesNotOpenListener(t *testing.T) {
	routes, err := (&sidecar{routing: &routing{}}).bindPlatformRoutesWithKeepalive(&sidecarconfig.PlatformRoutes{}, keepalive.ClientParameters{})
	if err != nil {
		t.Fatal(err)
	}
	if routes != nil {
		t.Fatalf("empty route configuration opened listener %v", routes.listen.Addr())
	}
}

func startPlatformClient(t *testing.T, routes map[string]*sidecarconfig.PlatformRoute, params keepalive.ClientParameters) *grpc.ClientConn {
	t.Helper()
	bound, err := (&sidecar{routing: &routing{}}).bindPlatformRoutesWithKeepalive(&sidecarconfig.PlatformRoutes{ListenAddress: proto.String("127.0.0.1:0"), Routes: routes}, params)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- bound.server.Serve(bound.listen) }()
	t.Cleanup(func() {
		closePlatformRoutes(bound)
		if err := <-done; err != nil {
			t.Errorf("platform route server stopped with error: %v", err)
		}
	})
	return grpcserver.NewClient(t, bound.listen.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(rawCodec{})),
	)
}

func TestPlatformRouteRecoversAfterSilentUpstreamBlackhole(t *testing.T) {
	original := startRouteBackend(t, "original")
	replacement := startRouteBackend(t, "replacement")
	proxy := startRouteTestProxy(t, original.address)
	client := startPlatformClient(t, map[string]*sidecarconfig.PlatformRoute{
		"control": plaintextRoute("/route.test.Service/", proxy.listener.Addr().String(), ""),
	}, keepalive.ClientParameters{Time: 10 * time.Second, Timeout: time.Second})

	firstCtx, cancelFirst := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancelFirst()
	first, got, err := exchange(firstCtx, client, "before-blackhole")
	if err != nil || got != "original:before-blackhole" {
		t.Fatalf("initial response = %q, %v", got, err)
	}
	oldStreamDone := make(chan error, 1)
	go func() {
		var response []byte
		oldStreamDone <- first.RecvMsg(&response)
	}()

	proxy.blackholeAndSwitch(replacement.address)
	select {
	case err := <-oldStreamDone:
		if err == nil {
			t.Fatal("blackholed stream ended successfully")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("sidecar did not discard the silent upstream transport")
	}
	// Only a new call may use the replacement. Never resend the in-flight message.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		attempt, stop := context.WithCancel(ctx)
		defer stop()
		_, got, err := exchange(attempt, client, "after-blackhole")
		if err != nil {
			return false, fmt.Sprintf("RPC through the recovered route failed: %v", err)
		}
		if got != "replacement:after-blackhole" {
			t.Fatalf("replacement response = %q", got)
		}
		return true, ""
	})
	if got := proxy.count.Load(); got < 2 {
		t.Fatalf("upstream connections = %d, want at least 2", got)
	}
}

type routeTestProxy struct {
	listener net.Listener
	mu       sync.Mutex
	backend  string
	tunnels  []*routeTestTunnel
	count    atomic.Int64
	done     chan struct{}
	writers  sync.WaitGroup
}

type routeTestTunnel struct {
	client    net.Conn
	backend   net.Conn
	blackhole atomic.Bool
}

func startRouteTestProxy(t *testing.T, backend string) *routeTestProxy {
	t.Helper()
	listener := listenertest.Loopback(t)
	proxy := &routeTestProxy{listener: listener, backend: backend, done: make(chan struct{})}
	go proxy.accept()
	t.Cleanup(proxy.close)
	return proxy
}

func (p *routeTestProxy) accept() {
	defer close(p.done)
	for {
		client, err := p.listener.Accept()
		if err != nil {
			return
		}
		p.mu.Lock()
		backendAddress := p.backend
		p.mu.Unlock()
		backend, err := net.DialTimeout("tcp", backendAddress, 5*time.Second)
		if err != nil {
			_ = client.Close()
			continue
		}
		tunnel := &routeTestTunnel{client: client, backend: backend}
		p.mu.Lock()
		p.tunnels = append(p.tunnels, tunnel)
		p.mu.Unlock()
		p.count.Add(1)
		p.writers.Add(2)
		go p.copy(tunnel, backend, client)
		go p.copy(tunnel, client, backend)
	}
}

func (p *routeTestProxy) copy(tunnel *routeTestTunnel, source, destination net.Conn) {
	defer p.writers.Done()
	buffer := make([]byte, 32*1024)
	for {
		count, err := source.Read(buffer)
		if count > 0 && !tunnel.blackhole.Load() {
			for written := 0; written < count; {
				n, writeErr := destination.Write(buffer[written:count])
				written += n
				if writeErr != nil {
					return
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (p *routeTestProxy) blackholeAndSwitch(backend string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, tunnel := range p.tunnels {
		tunnel.blackhole.Store(true)
	}
	p.backend = backend
}

func (p *routeTestProxy) close() {
	_ = p.listener.Close()
	<-p.done
	p.mu.Lock()
	for _, tunnel := range p.tunnels {
		_ = tunnel.client.Close()
		_ = tunnel.backend.Close()
	}
	p.mu.Unlock()
	p.writers.Wait()
}

func exchange(ctx context.Context, client *grpc.ClientConn, message string) (grpc.ClientStream, string, error) {
	stream, err := client.NewStream(ctx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, "/route.test.Service/Exchange")
	if err != nil {
		return nil, "", err
	}
	if err := stream.SendMsg([]byte(message)); err != nil {
		return nil, "", err
	}
	var response []byte
	err = stream.RecvMsg(&response)
	return stream, string(response), err
}

func TestPlatformRoutesDispatchAndIsolateRoutes(t *testing.T) {
	alpha := startRouteBackend(t, "alpha")
	beta := startRouteBackend(t, "beta")
	telemetry := startRouteBackend(t, "telemetry")

	alphaToken := writeRouteToken(t, "alpha-token")
	betaToken := writeRouteToken(t, "beta-token")
	client := startPlatformClient(t, map[string]*sidecarconfig.PlatformRoute{
		"alpha":       plaintextRoute("/route.alpha.Service/", alpha.address, alphaToken),
		"beta":        plaintextRoute("/route.beta.Service/", beta.address, betaToken),
		"telemetry":   plaintextRoute("/route.telemetry.Service/", telemetry.address, ""),
		"unavailable": plaintextRoute("/route.unavailable.Service/", listenertest.RefusingAddress(t), ""),
	}, keepalive.ClientParameters{})

	alpha.checkUnary(t, client, "alpha-request", "Bearer alpha-token")
	beta.checkUnary(t, client, "beta-request", "Bearer beta-token")
	telemetry.checkUnary(t, client, "event")

	streamCtx, cancelStream := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancelStream()
	streamCtx = routeMetadata(streamCtx, "stream")
	stream, err := client.NewStream(streamCtx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, "/route.alpha.Service/Exchange")
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range []string{"first", "second"} {
		if err := stream.SendMsg([]byte(message)); err != nil {
			t.Fatalf("send bidi message %q: %v", message, err)
		}
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatalf("half-close bidi stream: %v", err)
	}
	for _, want := range []string{"alpha:first", "alpha:second"} {
		var response []byte
		if err := stream.RecvMsg(&response); err != nil || string(response) != want {
			t.Fatalf("bidi response = %q, %v; want %q", response, err, want)
		}
	}
	var finalResponse []byte
	if err := stream.RecvMsg(&finalResponse); err != io.EOF {
		t.Fatalf("bidi completion = %q, %v; want clean EOF", finalResponse, err)
	}
	alpha.checkCall(t, "/route.alpha.Service/Exchange", "stream", "Bearer alpha-token")

	blockCtx, cancelBlock := context.WithCancel(t.Context())
	defer cancelBlock()
	blockCtx = routeMetadata(blockCtx, "blocking")
	blockStream, err := client.NewStream(blockCtx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, "/route.alpha.Service/Block")
	if err != nil {
		t.Fatal(err)
	}
	if err := blockStream.SendMsg([]byte("wait")); err != nil {
		t.Fatalf("start cancellable call: %v", err)
	}
	alpha.checkCall(t, "/route.alpha.Service/Block", "blocking", "Bearer alpha-token")
	waitRouteSignal(t, alpha.blockStarted, "blocking backend handler start")
	cancelBlock()
	waitRouteSignal(t, alpha.cancelObserved, "frontend cancellation observation")

	if _, err := invokeRouteUnary(t, client, "unknown", "ignored"); status.Code(err) != codes.Unimplemented {
		t.Fatalf("unknown service status = %v, want Unimplemented", err)
	}
	if _, err := invokeRouteUnary(t, client, "unavailable", "ignored"); status.Code(err) != codes.Unavailable {
		t.Fatalf("unavailable route status = %v, want Unavailable", err)
	}
	alpha.checkUnary(t, client, "after-failure", "Bearer alpha-token")
}

func TestPlatformRouteReadsTokenForEachCall(t *testing.T) {
	backend := startRouteBackend(t, "alpha")
	path := writeRouteToken(t, "initial")
	client := startPlatformClient(t, map[string]*sidecarconfig.PlatformRoute{
		"alpha": plaintextRoute("/route.alpha.Service/", backend.address, path),
	}, keepalive.ClientParameters{})

	backend.checkUnary(t, client, "first", "Bearer initial")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := invokeRouteUnary(t, client, "alpha", "missing"); status.Code(err) != codes.Unavailable {
		t.Fatalf("missing token status = %v, want Unavailable", err)
	}
	if err := os.WriteFile(path, []byte("rotated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The next call observed upstream must be this one, never the refused call.
	backend.checkUnary(t, client, "restored", "Bearer rotated")
}

func TestPlatformRouteRelaysUpstreamMetadataStatusAndDeadline(t *testing.T) {
	deadlines := make(chan time.Duration, 1)
	server := grpc.NewServer(grpc.ForceServerCodec(rawCodec{}), grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
		if err := stream.SendHeader(metadata.Pairs("x-upstream-header", "header-value")); err != nil {
			return err
		}
		stream.SetTrailer(metadata.Pairs("x-upstream-trailer", "trailer-value"))
		if method, _ := grpc.MethodFromServerStream(stream); method == "/route.test.Service/Failing" {
			return status.Error(codes.NotFound, "no such thing")
		}
		deadline, ok := stream.Context().Deadline()
		if !ok {
			return status.Error(codes.FailedPrecondition, "the call reached upstream without a deadline")
		}
		deadlines <- time.Until(deadline)
		var request []byte
		if err := stream.RecvMsg(&request); err != nil {
			return err
		}
		return stream.SendMsg(request)
	}))
	client := startPlatformClient(t, map[string]*sidecarconfig.PlatformRoute{
		"control": plaintextRoute("/route.test.Service/", grpcserver.Serve(t, server), ""),
	}, keepalive.ClientParameters{})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	wantValue := func(call string, md metadata.MD, key, want string) {
		t.Helper()
		if got := md.Get(key); !slices.Equal(got, []string{want}) {
			t.Errorf("%s %s = %q, want %q", call, key, got, want)
		}
	}

	var header, trailer metadata.MD
	var response []byte
	if err := client.Invoke(ctx, "/route.test.Service/Unary", []byte("payload"), &response, grpc.Header(&header), grpc.Trailer(&trailer)); err != nil || string(response) != "payload" {
		t.Fatalf("unary response = %q, %v", response, err)
	}
	if remaining := channeltest.ReceiveWithin(t, time.Second, deadlines, "upstream deadline"); remaining <= 0 || remaining > 30*time.Second {
		t.Fatalf("upstream deadline in %v, want within the caller's 30 s", remaining)
	}
	wantValue("unary", header, "x-upstream-header", "header-value")
	wantValue("unary", trailer, "x-upstream-trailer", "trailer-value")

	var failedTrailer metadata.MD
	err := client.Invoke(ctx, "/route.test.Service/Failing", []byte("payload"), &response, grpc.Trailer(&failedTrailer))
	if got := status.Convert(err); got.Code() != codes.NotFound || got.Message() != "no such thing" {
		t.Fatalf("failing call = %v, want the upstream status", err)
	}
	wantValue("failing", failedTrailer, "x-upstream-trailer", "trailer-value")
}

type routeBackend struct {
	name           string
	address        string
	observations   chan routeCall
	blockStarted   chan struct{}
	cancelObserved chan struct{}
}

type routeCall struct {
	method  string
	headers metadata.MD
}

func startRouteBackend(t *testing.T, name string) *routeBackend {
	t.Helper()
	backend := &routeBackend{
		name:           name,
		observations:   make(chan routeCall, 16),
		blockStarted:   make(chan struct{}),
		cancelObserved: make(chan struct{}),
	}
	server := grpc.NewServer(
		grpc.ForceServerCodec(rawCodec{}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 5 * time.Second}),
		grpc.UnknownServiceHandler(backend.handle),
	)
	backend.address = grpcserver.Serve(t, server)
	return backend
}

func (backend *routeBackend) handle(_ any, stream grpc.ServerStream) error {
	method, _ := grpc.MethodFromServerStream(stream)
	incoming, _ := metadata.FromIncomingContext(stream.Context())
	select {
	case backend.observations <- routeCall{method: method, headers: incoming}:
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
	if strings.HasSuffix(method, "/Block") {
		if err := stream.SendHeader(metadata.MD{}); err != nil {
			return err
		}
		close(backend.blockStarted)
		<-stream.Context().Done()
		close(backend.cancelObserved)
		return status.FromContextError(stream.Context().Err()).Err()
	}
	for {
		var request []byte
		if err := stream.RecvMsg(&request); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if err := stream.SendMsg([]byte(backend.name + ":" + string(request))); err != nil {
			return err
		}
		if strings.HasSuffix(method, "/Unary") {
			return nil
		}
	}
}

func writeRouteToken(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func routeMetadata(ctx context.Context, marker string) context.Context {
	return metadata.AppendToOutgoingContext(ctx,
		"authorization", "Bearer caller-token",
		"proxy-authorization", "Bearer caller-proxy-token",
		"x-agentplane-workload-token", "caller-workload-token",
		"x-test-route", marker,
	)
}

func invokeRouteUnary(t *testing.T, client *grpc.ClientConn, service, request string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var response []byte
	err := client.Invoke(routeMetadata(ctx, request), "/route."+service+".Service/Unary", []byte(request), &response)
	return string(response), err
}

func (backend *routeBackend) checkUnary(t *testing.T, client *grpc.ClientConn, request string, authorization ...string) {
	t.Helper()
	got, err := invokeRouteUnary(t, client, backend.name, request)
	want := backend.name + ":" + request
	if err != nil || got != want {
		t.Fatalf("%s unary response = %q, %v; want %q", backend.name, got, err, want)
	}
	backend.checkCall(t, "/route."+backend.name+".Service/Unary", request, authorization...)
}

func (backend *routeBackend) checkCall(t *testing.T, method, marker string, authorization ...string) {
	t.Helper()
	select {
	case call := <-backend.observations:
		if call.method != method {
			t.Fatalf("upstream method = %q, want %q", call.method, method)
		}
		for key, want := range map[string][]string{
			"authorization":               authorization,
			"proxy-authorization":         nil,
			"x-agentplane-workload-token": nil,
			"x-test-route":                {marker},
		} {
			if got := call.headers.Get(key); !slices.Equal(got, want) {
				t.Errorf("%s %s = %q, want %q", method, key, got, want)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("backend did not receive %s", method)
	}
}

func waitRouteSignal(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	channeltest.ClosedWithin(t, 3*time.Second, signal, what)
}

func plaintextRoute(prefix, upstream, tokenFile string) *sidecarconfig.PlatformRoute {
	plaintext := &sidecarconfig.RouteTransport_Plaintext{}
	if tokenFile != "" {
		plaintext.TokenFile = proto.String(tokenFile)
	}
	transport := &sidecarconfig.RouteTransport{Kind: &sidecarconfig.RouteTransport_Plaintext_{Plaintext: plaintext}}
	return &sidecarconfig.PlatformRoute{ServicePrefixes: []string{prefix}, Upstream: proto.String(upstream), Transport: transport}
}

func TestReloadProjectedRoutesKeepsActiveStream(t *testing.T) {
	original := startRouteBackend(t, "old")
	replacement := startRouteBackend(t, "new")
	central := startTestCentralProxy(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.yaml")
	project := func(data string) {
		t.Helper()
		next := path + ".next"
		if err := os.Symlink(writeRouteToken(t, data), next); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, path); err != nil {
			t.Fatal(err)
		}
	}
	settings := func(address string) string {
		return fmt.Sprintf(`
proxy:
  address: %s
  connect_handshake_timeout: 10s
  max_connect_refusal_body_bytes: 4096
  transport: {ca_file: %s, auth: {cert_file: %s, key_file: %s}}
read_header_timeout: 7s
idle_timeout: 42s
platform_routes:
  listen_address: 127.0.0.1:0
  routes:
    control:
      service_prefixes: [/route.test.Service/]
      upstream: %s
      transport: {plaintext: {}}
`, central.listener.Addr(), central.client.CAFile, central.client.CertFile, central.client.KeyFile, address)
	}
	project(settings(original.address))
	c, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := newSidecar(c)
	if err != nil {
		t.Fatal(err)
	}
	s.settingsPath = path
	s.handler = s.proxyHandler()
	bound, err := s.bindPlatformRoutes(c.GetPlatformRoutes())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- bound.server.Serve(bound.listen) }()
	t.Cleanup(func() {
		closePlatformRoutes(bound)
		s.stopProxy()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	client := grpcserver.NewClient(t, bound.listen.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDefaultCallOptions(grpc.ForceCodec(rawCodec{})))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	check := func(want string) grpc.ClientStream {
		t.Helper()
		stream, got, err := exchange(ctx, client, "call")
		if err != nil || got != want+":call" {
			t.Fatalf("response = %q, %v; want %s", got, err, want)
		}
		return stream
	}
	active := check("old")
	applied := s.pollConfig(nil)
	project(settings("invalid"))
	if s.pollConfig(applied) != nil {
		t.Fatal("accepted invalid route")
	}
	check("old")
	project(settings(replacement.address) + "listen_address: 127.0.0.1:9999\n")
	if s.pollConfig(applied) != nil {
		t.Fatal("partially applied a listener change")
	}
	check("old")
	project(settings(replacement.address))
	if s.pollConfig(applied) == nil {
		t.Fatal("failed to apply new projection")
	}
	check("new")
	if err := active.SendMsg([]byte("again")); err != nil {
		t.Fatal(err)
	}
	var response []byte
	if err := active.RecvMsg(&response); err != nil || string(response) != "old:again" {
		t.Fatalf("active stream = %q, %v", response, err)
	}
}
