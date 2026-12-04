package main

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health/grpc_health_v1"
)

const (
	noKubeTestNamespace = "no-kube-notifications-test"
	noKubeCallDeadline  = 30 * time.Second
)

var noKubeTestDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &noKubeTestDatabase))
}

type (
	noKubeActionService struct {
		actionpb.UnimplementedActionServiceServer
	}
	noKubeSessionDispatcher struct {
		dispatcherpb.UnimplementedSessionDispatcherServer
	}
)

func TestRunServesAuthenticatedNotificationsWithoutKubernetes(t *testing.T) {
	setKubernetesUnavailable(t)

	ca := peertesting.NewCA(t)
	policy := policyservice.NewAPIOnly(t, noKubeTestDatabase.Clone(t), noKubeTestNamespace,
		[]string{peertls.NotificationsURI}, nil, ca)
	serving := ca.IssueWithUsage(t, peertls.NotificationsURI, x509.ExtKeyUsageServerAuth)
	caller := ca.Issue(t, peertls.AppURI)
	callerCredentials, err := caller.ClientCredentials(peertls.NotificationsURI)
	if err != nil {
		t.Fatal(err)
	}

	tokens := t.TempDir()
	tokenFile := func(name string) string {
		path := filepath.Join(tokens, name)
		if err := os.WriteFile(path, []byte("test-peer-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	actionsAddress := grpcserver.ServeRegistered(t, func(server *grpc.Server) {
		actionpb.RegisterActionServiceServer(server, noKubeActionService{})
	})
	dispatcherAddress := grpcserver.ServeRegistered(t, func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServer(server, noKubeSessionDispatcher{})
	})

	grpcAddress := reserveAddress(t)
	httpAddress := reserveAddress(t)
	httpHost, httpPortText, err := net.SplitHostPort(httpAddress)
	if err != nil {
		t.Fatal(err)
	}
	httpPort, err := strconv.Atoi(httpPortText)
	if err != nil {
		t.Fatal(err)
	}
	c := defaultConfig()
	c.DatabaseURL = noKubeTestDatabase.URL
	c.Namespace = noKubeTestNamespace
	c.Host, c.HTTPPort = httpHost, httpPort
	c.RPC = listener.Config{
		ListenAddress: grpcAddress,
		TLS:           &listener.TLS{CertFile: serving.CertFile, KeyFile: serving.KeyFile},
		Auth:          []*listener.SPIFFEAuth{{CAFile: ca.RootFile}},
	}
	c.Actions = actionPeer{URL: "http://" + actionsAddress, TokenFile: tokenFile("actions"), RequestTimeoutSeconds: 5}
	c.SessionDispatcher = peer{Target: dispatcherAddress, TokenFile: tokenFile("dispatcher"), RequestTimeoutSeconds: 5}
	c.PolicyService = policy.Peer()
	c.ResolveWorkloadsViaPolicyService = true
	c.OperatorReaderServices = []string{peertls.AppURI}

	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- run(ctx, c) }()
	var runErr error
	joined := false
	stop := func() error {
		cancel()
		if !joined {
			select {
			case runErr = <-served:
				joined = true
			case <-time.After(noKubeCallDeadline):
				runErr = errors.New("run did not stop after cancellation")
				joined = true
			}
		}
		return runErr
	}
	t.Cleanup(func() {
		if err := stop(); !errors.Is(err, context.Canceled) {
			t.Errorf("run stopped with %v during cleanup, want context cancellation", err)
		}
	})

	connection, err := grpc.NewClient(grpcAddress, grpc.WithTransportCredentials(callerCredentials))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })

	deadline := time.Now().Add(noKubeCallDeadline)
	for {
		probeCtx, stopProbe := context.WithTimeout(t.Context(), time.Second)
		response, probeErr := grpc_health_v1.NewHealthClient(connection).Check(probeCtx, &grpc_health_v1.HealthCheckRequest{})
		stopProbe()
		if probeErr == nil && response.GetStatus() == grpc_health_v1.HealthCheckResponse_SERVING {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not start its gRPC health handler: %v", probeErr)
		}
		time.Sleep(20 * time.Millisecond)
	}

	watchCtx, stopWatch := context.WithTimeout(t.Context(), noKubeCallDeadline)
	stream, err := notificationspb.NewNotificationsClient(connection).WatchSubscriptions(watchCtx,
		&notificationspb.WatchSubscriptionsRequest{SessionId: "no-kube-startup-session"})
	if err != nil {
		stopWatch()
		t.Fatalf("authenticated Notifications call: %v", err)
	}
	frame, err := stream.Recv()
	stopWatch()
	if err != nil {
		t.Fatalf("receive authenticated Notifications snapshot: %v", err)
	}
	if frame.GetSnapshot() == nil {
		t.Fatalf("authenticated Notifications call returned %T, want a snapshot", frame.GetFrame())
	}

	if err := stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("run stopped with %v, want context cancellation", err)
	}
}

func TestRunDirectReaderReturnsKubernetesConfigurationError(t *testing.T) {
	setKubernetesUnavailable(t)
	want, err := inClusterDeps()
	if err == nil {
		t.Fatal("inClusterDeps succeeded without in-cluster configuration")
	}
	if want != (kubeDeps{}) {
		t.Fatalf("inClusterDeps returned dependencies with an error: %+v", want)
	}

	c := defaultConfig()
	c.DatabaseURL = noKubeTestDatabase.URL
	got := run(t.Context(), c)
	if got == nil || got.Error() != err.Error() {
		t.Fatalf("run direct-reader startup error = %v, want the kube configuration error %v", got, err)
	}
}

func setKubernetesUnavailable(t *testing.T) {
	t.Helper()
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "missing-kubeconfig"))
}

func reserveAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}
