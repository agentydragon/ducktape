package runtimegateway

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/emptypb"
)

func validSettings() *environmentsconfig.RuntimeGatewaySettings {
	return &environmentsconfig.RuntimeGatewaySettings{
		Rpc: &listenerconfig.Listener{
			ListenAddress: proto.String(":8083"),
			Tls:           &listenerconfig.TLS{CertFile: proto.String("/run/tls/tls.crt"), KeyFile: proto.String("/run/tls/tls.key")},
			Spiffe:        &listenerconfig.SpiffeAuth{CaFile: proto.String("/run/tls/ca.crt")},
		},
		EnvironmentsTarget: proto.String("sessions.test.svc:8080"),
		EnvironmentsTls: &peertlsconfig.ClientTLS{
			CaFile: proto.String("/run/tls/ca.crt"), ServerUri: proto.String(peertls.SessionDispatcherURI),
			CertFile: proto.String("/run/tls/tls.crt"), KeyFile: proto.String("/run/tls/tls.key"),
			ClientUri: proto.String(peertls.RuntimeProxyURI),
		},
		RunnerSecurity: &peertlsconfig.Security{Transport: &peertlsconfig.Security_Mtls{Mtls: &peertlsconfig.TLS{
			CertFile: proto.String("/run/tls/tls.crt"), KeyFile: proto.String("/run/tls/tls.key"), CaFile: proto.String("/run/tls/ca.crt"),
		}}},
		MetricsBindAddress: proto.String(":8080"), HealthProbeBindAddress: proto.String(":8081"),
		AssignmentTimeout: durationpb.New(30 * time.Second), RuntimeHeartbeatTimeout: durationpb.New(30 * time.Second),
		MaxReconnectDelay: durationpb.New(5 * time.Second), EnvironmentsMinConnectTimeout: durationpb.New(20 * time.Second),
		HttpReadHeaderTimeout: durationpb.New(10 * time.Second), ShutdownTimeout: durationpb.New(5 * time.Second),
	}
}

func gatewayWithCertificates(t *testing.T, ca *peertlstesting.CA) *environmentsconfig.RuntimeGatewaySettings {
	t.Helper()
	leaf := ca.Issue(t, peertls.RuntimeProxyURI)
	config := validSettings()
	config.Rpc.Tls = &listenerconfig.TLS{CertFile: &leaf.CertFile, KeyFile: &leaf.KeyFile}
	config.Rpc.Spiffe.CaFile = &leaf.CAFile
	config.EnvironmentsTls = peertlstesting.ClientTLSConfig(peertlstesting.ClientTLS(leaf, peertls.RuntimeProxyURI, peertls.EnvironmentControllerURI))
	config.RunnerSecurity.GetMtls().CertFile = &leaf.CertFile
	config.RunnerSecurity.GetMtls().KeyFile = &leaf.KeyFile
	config.RunnerSecurity.GetMtls().CaFile = &leaf.CAFile
	return config
}

func TestGatewayListenerRequiresRuntimeProxyCertificate(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	config := gatewayWithCertificates(t, ca)
	server, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer server.rpc.Stop()
	defer server.observer.Close()

	other := ca.Issue(t, peertls.EnvironmentControllerURI)
	config.Rpc.Tls = &listenerconfig.TLS{CertFile: &other.CertFile, KeyFile: &other.KeyFile}
	if _, err := New(config); err == nil {
		t.Fatal("gateway accepted a Environment Controller certificate on its listener")
	}
}

func TestSettingsRequireTimingAndAuthenticatedPeers(t *testing.T) {
	config := validSettings()
	if err := protosettings.Validate(config); err != nil {
		t.Fatal(err)
	}
	for name, clear := range map[string]func(*environmentsconfig.RuntimeGatewaySettings){
		"assignment_timeout":               func(s *environmentsconfig.RuntimeGatewaySettings) { s.AssignmentTimeout = nil },
		"runtime_heartbeat_timeout":        func(s *environmentsconfig.RuntimeGatewaySettings) { s.RuntimeHeartbeatTimeout = nil },
		"max_reconnect_delay":              func(s *environmentsconfig.RuntimeGatewaySettings) { s.MaxReconnectDelay = nil },
		"environments_min_connect_timeout": func(s *environmentsconfig.RuntimeGatewaySettings) { s.EnvironmentsMinConnectTimeout = nil },
		"http_read_header_timeout":         func(s *environmentsconfig.RuntimeGatewaySettings) { s.HttpReadHeaderTimeout = nil },
		"shutdown_timeout":                 func(s *environmentsconfig.RuntimeGatewaySettings) { s.ShutdownTimeout = nil },
	} {
		missing := validSettings()
		clear(missing)
		if err := protosettings.Validate(missing); err == nil {
			t.Errorf("accepted settings without %s", name)
		}
	}
	got, err := validateSettings(config)
	if err != nil {
		t.Fatal(err)
	}
	if got.maxReconnectDelay != 5*time.Second || got.assignmentTimeout != 30*time.Second || got.runtimeHeartbeatTimeout != 30*time.Second {
		t.Fatalf("watch timing = %s, %s and %s", got.maxReconnectDelay, got.assignmentTimeout, got.runtimeHeartbeatTimeout)
	}
	if got.environmentsConnectParams().MinConnectTimeout != 20*time.Second || got.httpReadHeaderTimeout != 10*time.Second || got.shutdownTimeout != 5*time.Second {
		t.Fatalf("unexpected gateway timeouts: %+v", got)
	}
	if got.environmentsTLS.ClientURI != peertls.RuntimeProxyURI || got.runnerSecurity.Mode != peertls.MutualTLS {
		t.Fatalf("gateway peer identities were not retained: %+v", got)
	}
}

func TestSettingsRejectInsecureRuntimeAndWatchTiming(t *testing.T) {
	tests := map[string]func(*environmentsconfig.RuntimeGatewaySettings){
		"insecure runtime": func(s *environmentsconfig.RuntimeGatewaySettings) {
			s.RunnerSecurity = &peertlsconfig.Security{Transport: &peertlsconfig.Security_Insecure_{Insecure: &peertlsconfig.Security_Insecure{}}}
		},
		"wrong caller identity": func(s *environmentsconfig.RuntimeGatewaySettings) {
			s.EnvironmentsTls.ClientUri = proto.String(peertls.EnvironmentControllerURI)
		},
		"assignment timeout before interval": func(s *environmentsconfig.RuntimeGatewaySettings) {
			s.MaxReconnectDelay = durationpb.New(10 * time.Second)
			s.AssignmentTimeout = durationpb.New(5 * time.Second)
		},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			config := validSettings()
			change(config)
			if _, err := validateSettings(config); err == nil {
				t.Fatal("accepted invalid Runtime gateway settings")
			}
		})
	}
}

func TestEnvironmentsBackoffFitsReconnectBudget(t *testing.T) {
	for _, budget := range []time.Duration{5 * time.Second, 200 * time.Millisecond} {
		cfg := (settings{maxReconnectDelay: budget}).environmentsConnectParams().Backoff
		if cfg.BaseDelay <= 0 || cfg.BaseDelay > budget || cfg.MaxDelay < cfg.BaseDelay ||
			time.Duration(float64(cfg.MaxDelay)*(1+cfg.Jitter)) > budget {
			t.Fatalf("backoff %+v exceeds %s with jitter", cfg, budget)
		}
	}
}

type assignments struct {
	environmentpb.UnimplementedEnvironmentServiceServer
}

func (assignments) WatchRuntimeAssignments(_ *environmentpb.WatchRuntimeAssignmentsRequest, stream grpc.ServerStreamingServer[environmentpb.WatchRuntimeAssignmentsResponse]) error {
	if err := stream.Send(&environmentpb.WatchRuntimeAssignmentsResponse{
		Frame: &environmentpb.WatchRuntimeAssignmentsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}},
	}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func TestAssignmentWatchWaitsForRedialAndReportsProlongedOutage(t *testing.T) {
	s, err := New(gatewayWithCertificates(t, peertlstesting.NewCA(t)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.rpc.Stop()
	defer s.observer.Close()

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		listener := bufconn.Listen(1 << 20)
		server := grpc.NewServer()
		environmentpb.RegisterEnvironmentServiceServer(server, assignments{})
		go func() { _ = server.Serve(listener) }()
		defer server.Stop()
		var available atomic.Bool
		var dials atomic.Int32
		conn, err := grpc.NewClient("passthrough:///sessions",
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithConnectParams(s.runtime.environmentsConnectParams()),
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
				if available.Load() {
					return listener.DialContext(ctx)
				}
				dials.Add(1)
				return nil, errors.New("Sessions unavailable")
			}))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = s.watchAssignments(ctx, conn)
		}()

		// The first refusal is visible. Subsequent dials belong to gRPC.
		time.Sleep(s.runtime.assignmentTimeout - time.Second)
		synctest.Wait()
		if dials.Load() < 2 || s.reconnects.Load() != 1 {
			t.Fatalf("got %d dials, %d watch failures during outage", dials.Load(), s.reconnects.Load())
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if got := s.reconnects.Load(); got != 2 {
			t.Fatalf("got %d failures, want another diagnostic after the assignment timeout", got)
		}
		if s.Check() == nil {
			t.Fatal("ready before receiving an assignment snapshot")
		}
		// A new transport must wake the watch before its next diagnostic.
		available.Store(true)
		time.Sleep(s.runtime.maxReconnectDelay + time.Second)
		synctest.Wait()
		if err := s.Check(); err != nil {
			t.Fatalf("watch did not synchronize after redial: %v", err)
		}
		if got := s.reconnects.Load(); got != 2 {
			t.Fatalf("unexpected watch failures during recovery: %d", got)
		}

		// Disconnect again. Redial must neither invalidate the last snapshot
		// immediately nor keep it fresh through an extended outage.
		available.Store(false)
		server.Stop()
		time.Sleep(time.Second)
		synctest.Wait()
		if err := s.Check(); err != nil {
			t.Fatalf("lost a fresh snapshot on disconnect: %v", err)
		}
		time.Sleep(s.runtime.assignmentTimeout)
		synctest.Wait()
		if s.Check() == nil {
			t.Fatal("assignment snapshot remained fresh through the outage")
		}
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("gateway shutdown did not interrupt the redial wait")
		}
	})
}

func TestStalledEnvironmentsDialRetries(t *testing.T) {
	config := validSettings()
	config.EnvironmentsMinConnectTimeout = durationpb.New(2 * time.Second)
	runtime, err := validateSettings(config)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		var dials atomic.Int32
		conn, err := grpc.NewClient("passthrough:///sessions",
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithConnectParams(runtime.environmentsConnectParams()),
			grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
				dials.Add(1)
				<-ctx.Done()
				return nil, ctx.Err()
			}))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.Connect()
		time.Sleep(2*time.Second - time.Nanosecond)
		synctest.Wait()
		if dials.Load() != 1 {
			t.Fatalf("expected one stalled dial, got %d", dials.Load())
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if dials.Load() != 2 {
			t.Fatalf("expected redial after configured timeout and backoff, got %d attempts", dials.Load())
		}
	})
}

// oneRuntime assigns the gateway a single serving Runtime.
type oneRuntime struct {
	environmentpb.UnimplementedEnvironmentServiceServer
	assignment *environmentpb.RuntimeAssignment
}

func (o oneRuntime) WatchRuntimeAssignments(_ *environmentpb.WatchRuntimeAssignmentsRequest, stream grpc.ServerStreamingServer[environmentpb.WatchRuntimeAssignmentsResponse]) error {
	for _, frame := range []*environmentpb.WatchRuntimeAssignmentsResponse{
		{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Upsert{Upsert: o.assignment}},
		{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}},
	} {
		if err := stream.Send(frame); err != nil {
			return err
		}
	}
	<-stream.Context().Done()
	return nil
}

// slowReadRuntime answers a process read only once release closes.
type slowReadRuntime struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	executorpb.UnimplementedExecutorServer
	reading, release chan struct{}
}

func (r slowReadRuntime) WatchState(request *environmentruntimepb.WatchStateRequest, stream grpc.ServerStreamingServer[environmentruntimepb.WatchStateResponse]) error {
	if err := stream.Send(&environmentruntimepb.WatchStateResponse{
		EnvironmentUid: request.EnvironmentUid, IncarnationUid: request.IncarnationUid, EnvironmentRuntimeBootId: "boot",
	}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return nil
}

func (r slowReadRuntime) ReadProcess(ctx context.Context, _ *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
	close(r.reading)
	select {
	case <-r.release:
		return &executorpb.ReadProcessResponse{NextSeq: 7}, nil
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	}
}

func TestShutdownFinishesCallsInFlight(t *testing.T) {
	const runtimeURI = "spiffe://agentplane/test/box/test-peer"
	ca := peertlstesting.NewCA(t)
	serve := func(uri string, register func(*grpc.Server)) string {
		credentials, err := ca.Issue(t, uri).ServerCredentials(peertls.RuntimeProxyURI)
		if err != nil {
			t.Fatal(err)
		}
		server := grpc.NewServer(grpc.Creds(credentials))
		register(server)
		return grpcserver.Serve(t, server)
	}
	runtime := slowReadRuntime{reading: make(chan struct{}), release: make(chan struct{})}
	runtimeAddress, err := netip.ParseAddrPort(serve(runtimeURI, func(server *grpc.Server) {
		environmentruntimepb.RegisterEnvironmentRuntimeServer(server, runtime)
		executorpb.RegisterExecutorServer(server, runtime)
	}))
	if err != nil {
		t.Fatal(err)
	}
	config := gatewayWithCertificates(t, ca)
	config.EnvironmentsTarget = proto.String(serve(peertls.EnvironmentControllerURI, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, oneRuntime{assignment: &environmentpb.RuntimeAssignment{
			EnvironmentUid: "box-uid", EnvironmentName: "box", IncarnationUid: "pod", ExpectedPeerUri: runtimeURI,
			Host: runtimeAddress.Addr().String(), Port: uint32(runtimeAddress.Port()), AcceptedBootId: "boot", Generation: 1,
			Admission: environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING,
		}})
	}))
	listener, inherited := listenertest.InheritedTCP(t)
	config.Rpc.ListenAddress = &inherited
	config.MetricsBindAddress, config.HealthProbeBindAddress = proto.String("127.0.0.1:0"), proto.String("127.0.0.1:0")
	gateway, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	service := grpcserver.StartService(t, 30*time.Second, gateway.Start)
	conn := ca.Connect(t, listener.Addr().String(), peertls.CentralSamplerURI, peertls.RuntimeProxyURI)
	service.WaitServing(t, conn)
	eventually.Eventually(t, "the gateway to connect to the Runtime", func() bool {
		_, connected, _ := gateway.observer.Stats()
		return connected == 1
	})

	read := make(chan error, 1)
	go func() {
		_, err := executorpb.NewExecutorClient(conn).ReadProcess(t.Context(), &executorpb.ReadProcessRequest{
			EnvironmentUid: "box-uid", ExecutionSessionId: "session", RequestId: "read", ProcessId: "process", MaxBytes: 1,
			Scope: &executorpb.ExecutionScope{
				ExpectedIncarnationUid: "pod", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: "sampler-session"},
			},
		})
		read <- err
	}()
	channeltest.ClosedWithin(t, 10*time.Second, runtime.reading, "read at the Runtime")
	stopped := make(chan error, 1)
	go func() { stopped <- service.Stop() }()
	// The connection leaves READY once the stopping gateway has told it to send no more calls.
	leaving, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if !conn.WaitForStateChange(leaving, connectivity.Ready) {
		t.Fatal("gateway did not start draining its connections")
	}
	close(runtime.release)
	if err := channeltest.ReceiveWithin(t, 10*time.Second, read, "read in flight"); err != nil {
		t.Fatalf("read in flight at shutdown: %v", err)
	}
	if err := channeltest.ReceiveWithin(t, 10*time.Second, stopped, "gateway stop"); err != nil {
		t.Fatal(err)
	}
}

func TestStalledHTTPPeer(t *testing.T) {
	config := validSettings()
	config.HttpReadHeaderTimeout = durationpb.New(2 * time.Second)
	config.ShutdownTimeout = durationpb.New(250 * time.Millisecond)
	runtime, err := validateSettings(config)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		listener := bufconn.Listen(4096)
		done := make(chan error, 1)
		go func() { done <- runtime.serveHTTP(ctx, listener, http.NotFoundHandler()) }()
		stall := func() net.Conn {
			t.Helper()
			conn, err := listener.DialContext(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: ")); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			return conn
		}
		checkClosed := func(conn net.Conn, want time.Duration) {
			t.Helper()
			defer conn.Close()
			start := time.Now()
			if n, err := conn.Read(make([]byte, 1)); n != 0 || err == nil {
				t.Fatalf("expected closed connection, got %d bytes, %v", n, err)
			}
			if got := time.Since(start); got != want {
				t.Fatalf("connection closed after %s, want %s", got, want)
			}
		}
		checkClosed(stall(), 2*time.Second)
		conn := stall()
		cancel()
		checkClosed(conn, 250*time.Millisecond)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}
