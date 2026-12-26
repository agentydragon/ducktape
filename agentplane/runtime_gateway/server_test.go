package runtimegateway

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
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
	}
}

func gatewayWithCertificates(t *testing.T, ca *peertlstesting.CA) *environmentsconfig.RuntimeGatewaySettings {
	t.Helper()
	leaf := ca.Issue(t, peertls.RuntimeProxyURI)
	config := validSettings()
	config.Rpc.Tls = &listenerconfig.TLS{CertFile: &leaf.CertFile, KeyFile: &leaf.KeyFile}
	config.Rpc.Spiffe.CaFile = &leaf.CAFile
	config.EnvironmentsTls = peertlstesting.ClientTLSConfig(peertlstesting.ClientTLS(leaf, peertls.RuntimeProxyURI, peertls.SandboxControllerURI))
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

	other := ca.Issue(t, peertls.SandboxControllerURI)
	config.Rpc.Tls = &listenerconfig.TLS{CertFile: &other.CertFile, KeyFile: &other.KeyFile}
	if _, err := New(config); err == nil {
		t.Fatal("gateway accepted a Sandbox Controller certificate on its listener")
	}
}

func TestSettingsDefaultWatchTimingAndRequireAuthenticatedPeers(t *testing.T) {
	config := validSettings()
	if err := protosettings.Validate(config); err != nil {
		t.Fatal(err)
	}
	got, err := validateSettings(config)
	if err != nil {
		t.Fatal(err)
	}
	if got.maxReconnectDelay != 5*time.Second || got.assignmentTimeout != 30*time.Second {
		t.Fatalf("watch timing defaults = %s and %s", got.maxReconnectDelay, got.assignmentTimeout)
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
			s.EnvironmentsTls.ClientUri = proto.String(peertls.SandboxControllerURI)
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
	for _, budget := range []time.Duration{defaultMaxReconnectDelay, 200 * time.Millisecond} {
		cfg := environmentsConnectParams(budget).Backoff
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
			grpc.WithConnectParams(environmentsConnectParams(s.runtime.maxReconnectDelay)),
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
