package relay

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestBindPlatformRoutesWithoutRoutesDoesNotOpenListener(t *testing.T) {
	routes, err := (&sidecar{}).bindPlatformRoutesWithKeepalive(platformRoutesConfig{}, keepalive.ClientParameters{})
	if err != nil {
		t.Fatal(err)
	}
	if routes != nil {
		t.Fatalf("empty route configuration opened listener %v", routes.listen.Addr())
	}
}

func startPlatformClient(t *testing.T, routes map[string]platformRouteConfig, params keepalive.ClientParameters) *grpc.ClientConn {
	t.Helper()
	bound, err := (&sidecar{}).bindPlatformRoutesWithKeepalive(platformRoutesConfig{ListenAddress: "127.0.0.1:0", Routes: routes}, params)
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
	client, err := grpc.NewClient(bound.listen.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(rawCodec{})),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestPlatformRouteRecoversAfterSilentUpstreamBlackhole(t *testing.T) {
	original := startRouteBackend(t, "original")
	replacement := startRouteBackend(t, "replacement")
	proxy := startRouteTestProxy(t, original.address)
	client := startPlatformClient(t, map[string]platformRouteConfig{
		"control": {ServicePrefixes: []string{"/route.test.Service/"}, Upstream: proxy.listener.Addr().String(), Transport: plaintextRouteTransportConfig{}},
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
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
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
	deadListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddress := deadListener.Addr().String()
	if err := deadListener.Close(); err != nil {
		t.Fatal(err)
	}

	alphaToken := writeRouteToken(t, "alpha-token")
	betaToken := writeRouteToken(t, "beta-token")
	client := startPlatformClient(t, map[string]platformRouteConfig{
		"alpha":       {ServicePrefixes: []string{"/route.alpha.Service/"}, Upstream: alpha.address, Transport: plaintextRouteTransportConfig{TokenFile: alphaToken}},
		"beta":        {ServicePrefixes: []string{"/route.beta.Service/"}, Upstream: beta.address, Transport: plaintextRouteTransportConfig{TokenFile: betaToken}},
		"telemetry":   {ServicePrefixes: []string{"/route.telemetry.Service/"}, Upstream: telemetry.address, Transport: plaintextRouteTransportConfig{}},
		"unavailable": {ServicePrefixes: []string{"/route.unavailable.Service/"}, Upstream: deadAddress, Transport: plaintextRouteTransportConfig{}},
	}, keepalive.ClientParameters{})

	for _, test := range []struct {
		service string
		want    string
	}{
		{service: "alpha", want: "alpha:alpha-request"},
		{service: "beta", want: "beta:beta-request"},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer caller-token", "x-test-route", test.service)
		got, err := invokeRouteUnary(ctx, client, "/route."+test.service+".Service/Unary", test.service+"-request")
		cancel()
		if err != nil {
			t.Fatalf("%s unary call: %v", test.service, err)
		}
		if got != test.want {
			t.Fatalf("%s unary response = %q, want %q", test.service, got, test.want)
		}
		observed := receiveRouteCall(t, map[string]*routeBackend{
			"alpha": alpha, "beta": beta,
		}[test.service])
		wantToken := "Bearer " + test.service + "-token"
		if len(observed.authorization) != 1 || observed.authorization[0] != wantToken {
			t.Fatalf("%s upstream authorization = %v, want only %q", test.service, observed.authorization, wantToken)
		}
		if len(observed.routeMarker) != 1 || observed.routeMarker[0] != test.service {
			t.Fatalf("%s forwarded route marker = %v", test.service, observed.routeMarker)
		}
	}

	telemetryCtx, cancelTelemetry := context.WithTimeout(context.Background(), 3*time.Second)
	telemetryCtx = metadata.AppendToOutgoingContext(telemetryCtx, "authorization", "Bearer caller-token")
	if got, err := invokeRouteUnary(telemetryCtx, client, "/route.telemetry.Service/Unary", "event"); err != nil || got != "telemetry:event" {
		cancelTelemetry()
		t.Fatalf("telemetry unary = %q, %v", got, err)
	}
	cancelTelemetry()
	if observed := receiveRouteCall(t, telemetry); len(observed.authorization) != 0 {
		t.Fatalf("unauthenticated telemetry forwarded authorization %v", observed.authorization)
	}

	streamCtx, cancelStream := context.WithTimeout(context.Background(), 3*time.Second)
	streamCtx = metadata.AppendToOutgoingContext(streamCtx, "authorization", "Bearer caller-token")
	stream, err := client.NewStream(streamCtx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, "/route.alpha.Service/Exchange")
	if err != nil {
		cancelStream()
		t.Fatal(err)
	}
	for _, message := range []string{"first", "second"} {
		if err := stream.SendMsg([]byte(message)); err != nil {
			cancelStream()
			t.Fatalf("send bidi message %q: %v", message, err)
		}
	}
	if err := stream.CloseSend(); err != nil {
		cancelStream()
		t.Fatalf("half-close bidi stream: %v", err)
	}
	for _, want := range []string{"alpha:first", "alpha:second"} {
		var response []byte
		if err := stream.RecvMsg(&response); err != nil || string(response) != want {
			cancelStream()
			t.Fatalf("bidi response = %q, %v; want %q", response, err, want)
		}
	}
	var finalResponse []byte
	if err := stream.RecvMsg(&finalResponse); err == nil {
		cancelStream()
		t.Fatalf("bidi stream had unexpected final response %q", finalResponse)
	}
	cancelStream()
	_ = receiveRouteCall(t, alpha)

	blockCtx, cancelBlock := context.WithCancel(context.Background())
	blockStream, err := client.NewStream(blockCtx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, "/route.alpha.Service/Block")
	if err != nil {
		cancelBlock()
		t.Fatal(err)
	}
	if err := blockStream.SendMsg([]byte("wait")); err != nil {
		cancelBlock()
		t.Fatalf("start cancellable call: %v", err)
	}
	_ = receiveRouteCall(t, alpha)
	waitRouteSignal(t, alpha.blockStarted, "blocking backend handler did not start")
	cancelBlock()
	waitRouteSignal(t, alpha.cancelObserved, "backend did not observe frontend cancellation")

	unknownCtx, cancelUnknown := context.WithTimeout(context.Background(), 3*time.Second)
	_, unknownErr := invokeRouteUnary(unknownCtx, client, "/route.unknown.Service/Unary", "ignored")
	cancelUnknown()
	if status.Code(unknownErr) != codes.Unimplemented {
		t.Fatalf("unknown service status = %v, want Unimplemented", unknownErr)
	}

	failedCtx, cancelFailed := context.WithTimeout(context.Background(), 3*time.Second)
	_, failedErr := invokeRouteUnary(failedCtx, client, "/route.unavailable.Service/Unary", "ignored")
	cancelFailed()
	if status.Code(failedErr) != codes.Unavailable {
		t.Fatalf("unavailable route status = %v, want Unavailable", failedErr)
	}
	healthyCtx, cancelHealthy := context.WithTimeout(context.Background(), 3*time.Second)
	got, healthyErr := invokeRouteUnary(healthyCtx, client, "/route.alpha.Service/Unary", "after-failure")
	cancelHealthy()
	if healthyErr != nil || got != "alpha:after-failure" {
		t.Fatalf("healthy route after isolated failure = %q, %v", got, healthyErr)
	}
}

type routeBackend struct {
	name           string
	address        string
	observations   chan routeCall
	blockStarted   chan struct{}
	cancelObserved chan struct{}
}

type routeCall struct {
	method        string
	authorization []string
	routeMarker   []string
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
	case backend.observations <- routeCall{
		method:        method,
		authorization: append([]string(nil), incoming.Get("authorization")...),
		routeMarker:   append([]string(nil), incoming.Get("x-test-route")...),
	}:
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

func invokeRouteUnary(ctx context.Context, client *grpc.ClientConn, method, request string) (string, error) {
	var response []byte
	err := client.Invoke(ctx, method, []byte(request), &response)
	return string(response), err
}

func receiveRouteCall(t *testing.T, backend *routeBackend) routeCall {
	t.Helper()
	select {
	case observed := <-backend.observations:
		return observed
	case <-time.After(3 * time.Second):
		t.Fatal("backend did not receive the expected RPC")
		return routeCall{}
	}
}

func waitRouteSignal(t *testing.T, signal <-chan struct{}, failure string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal(failure)
	}
}
