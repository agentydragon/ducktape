package main

import (
	"context"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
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
	policy := policyservice.NewWithWorkloadReader(
		t, noKubeTestNamespace, peertls.NotificationsURI, peertls.NotificationsURI, []string{noKubeTestNamespace},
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
	actions, sessionDispatcher := bearerPeers("http://127.0.0.1:1", tokenFile("actions"), "127.0.0.1:1", tokenFile("dispatcher"))
	c := config{
		settings: &notificationconfig.Settings{
			Namespace: proto.String(noKubeTestNamespace),
			// Port 0: the HTTP listener takes any free port; the test only calls gRPC.
			Host: proto.String("127.0.0.1"), HttpPort: proto.Int32(0),
			Rpc:     spiffeListener(grpcAddressFD, serving),
			Actions: actions, SessionDispatcher: sessionDispatcher,
			PolicyService:          policyServiceSettings(policy.Peer()),
			OperatorReaderServices: []string{peertls.AppURI},
		},
		databaseURL: noKubeTestDatabase.URL,
	}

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
