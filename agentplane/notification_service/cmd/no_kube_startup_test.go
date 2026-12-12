package main

import (
	"context"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"k8s.io/apimachinery/pkg/runtime"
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
	configtest.WithoutKubernetes(t)

	ca := peertesting.NewCA(t)
	scheme := runtime.NewScheme()
	if err := policyapi.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	objects := clientfake.NewClientBuilder().WithScheme(scheme).Build()
	policy, _ := policyservice.NewWithWorkloadReader(
		t, objects, noKubeTestNamespace, peertls.NotificationsURI, peertls.NotificationsURI, []string{noKubeTestNamespace},
	)
	identity := policy.CreateIdentityAndWait(t, "no-kube-workload")
	workloadURI := policy.RegisterStandingWorkload(t, identity, workloadid.ID{
		Namespace: noKubeTestNamespace, Name: "no-kube-workload", CredentialID: "0123456789abcdef0123456789abcdef",
	})
	serving := ca.IssueWithUsage(t, peertls.NotificationsURI, x509.ExtKeyUsageServerAuth)

	grpcListener, grpcAddressFD := listenertest.InheritedTCP(t)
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
		ListenAddress: grpcAddressFD,
		TLS:           &listener.TLS{CertFile: serving.CertFile, KeyFile: serving.KeyFile},
		Auth:          []*listener.SPIFFEAuth{{CAFile: ca.RootFile}},
	}
	c.Actions = actionPeer{URL: "http://127.0.0.1:1", TokenFile: tokenFile("actions"), RequestTimeoutSeconds: 5}
	c.SessionDispatcher = peer{Target: "127.0.0.1:1", TokenFile: tokenFile("dispatcher"), RequestTimeoutSeconds: 5}
	c.PolicyService = policy.Peer()
	c.OperatorReaderServices = []string{peertls.AppURI}

	server := grpcserver.StartService(t, noKubeCallDeadline, func(ctx context.Context) error { return run(ctx, c) })
	defer func() {
		if err := server.Stop(); !errors.Is(err, context.Canceled) {
			t.Errorf("service stopped with %v, want context cancellation", err)
		}
	}()

	connection := ca.Connect(t, grpcListener.Addr().String(), workloadURI, peertls.NotificationsURI)

	server.WaitServing(t, connection)

	callCtx, stopCall := context.WithTimeout(t.Context(), noKubeCallDeadline)
	defer stopCall()
	response, err := notificationspb.NewNotificationsClient(connection).ListSubscriptions(callCtx,
		&notificationspb.ListSubscriptionsRequest{})
	if err != nil {
		t.Fatalf("authenticated Notifications call: %v", err)
	}
	if len(response.GetSubscriptions()) != 0 {
		t.Fatalf("authenticated Notifications call returned %d subscriptions, want an empty list", len(response.GetSubscriptions()))
	}
}
