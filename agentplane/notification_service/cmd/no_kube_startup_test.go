package main

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health/grpc_health_v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	noKubeTestNamespace = "no-kube-notifications-test"
	noKubeCallDeadline  = 30 * time.Second
)

var noKubeTestDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(policyservice.RunTests(func() int {
		return postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &noKubeTestDatabase)
	}))
}

func TestRunServesAuthenticatedNotificationsWithoutKubernetes(t *testing.T) {
	setKubernetesUnavailable(t)

	ca := peertesting.NewCA(t)
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{policyapi.AddToScheme, workloadapi.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	objects := clientfake.NewClientBuilder().WithScheme(scheme).Build()
	policy, _ := policyservice.NewWithWorkloadReader(
		t, objects, noKubeTestNamespace, peertls.NotificationsURI, peertls.NotificationsURI, []string{noKubeTestNamespace},
	)
	identity := policy.CreateIdentityAndWait(t, "no-kube-workload")
	workloadID := workloadid.ID{
		Namespace: noKubeTestNamespace, Name: "no-kube-workload", CredentialID: "0123456789abcdef0123456789abcdef",
	}
	workloadURI, err := workloadID.URI()
	if err != nil {
		t.Fatal(err)
	}
	record := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: noKubeTestNamespace, Name: workloadID.Name},
		Spec: workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{
			Identity: &workloadapi.IdentitySubject{Name: identity.Name, UID: types.UID(identity.UID)},
		}},
		Status: workloadapi.WorkloadCredentialStatus{CredentialID: workloadID.CredentialID, URI: workloadURI},
	}
	if err := objects.Create(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	serving := ca.IssueWithUsage(t, peertls.NotificationsURI, x509.ExtKeyUsageServerAuth)
	caller := ca.Issue(t, workloadURI)
	callerCredentials, err := caller.ClientCredentials(peertls.NotificationsURI)
	if err != nil {
		t.Fatal(err)
	}

	grpcListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = grpcListener.Close() })
	grpcAddress := grpcListener.Addr().String()
	grpcFD := duplicateListenerFD(t, grpcListener)
	tokens := t.TempDir()
	tokenFile := func(name string) string {
		path := filepath.Join(tokens, name)
		if err := os.WriteFile(path, []byte("test-peer-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// These clients connect lazily and no work is queued, so the startup test does not need backend servers.
	c := defaultConfig()
	c.DatabaseURL = noKubeTestDatabase.URL
	c.Namespace = noKubeTestNamespace
	c.Host, c.HTTPPort = "127.0.0.1", 0
	c.RPC = listener.Config{
		ListenAddress: fmt.Sprintf("fd:%d", grpcFD),
		TLS:           &listener.TLS{CertFile: serving.CertFile, KeyFile: serving.KeyFile},
		Auth:          []*listener.SPIFFEAuth{{CAFile: ca.RootFile}},
	}
	c.Actions = actionPeer{URL: "http://127.0.0.1:1", TokenFile: tokenFile("actions"), RequestTimeoutSeconds: 5}
	c.SessionDispatcher = peer{Target: "127.0.0.1:1", TokenFile: tokenFile("dispatcher"), RequestTimeoutSeconds: 5}
	c.PolicyService = policy.Peer()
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

func setKubernetesUnavailable(t *testing.T) {
	t.Helper()
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "missing-kubeconfig"))
}

func duplicateListenerFD(t *testing.T, listener net.Listener) int {
	t.Helper()
	tcpListener, ok := listener.(*net.TCPListener)
	if !ok {
		t.Fatalf("listener %T is not a TCP listener", listener)
	}
	file, err := tcpListener.File()
	if err != nil {
		t.Fatal(err)
	}
	fd, dupErr := syscall.Dup(int(file.Fd()))
	closeErr := file.Close()
	if dupErr != nil {
		t.Fatal(dupErr)
	}
	if closeErr != nil {
		syscall.Close(fd)
		t.Fatal(closeErr)
	}
	return fd
}
