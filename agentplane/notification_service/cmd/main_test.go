package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"google.golang.org/protobuf/proto"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/postgres/probes"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

const (
	testAudience  = "test-notification-service"
	testNamespace = "test-namespace"
	// callDeadline only bounds a call that stopped making progress, so a hang fails the test.
	callDeadline = 30 * time.Second

	sandboxName = "test-sandbox"
	otherName   = "test-other"
	testSession = "test-session"
	webhookKey  = "test-webhook-secret-of-sixteen-or-more"
)

type acceptanceWorkloadSet struct {
	sandbox *workloadauthtesting.Workload
	other   *workloadauthtesting.Workload
}

var acceptanceWorkloads *acceptanceWorkloadSet

type testActionService struct {
	actionpb.UnimplementedActionServiceServer
}

func (testActionService) GetActionRequest(ctx context.Context, _ *actionpb.GetActionRequestRequest) (*actionpb.GetActionRequestResponse, error) {
	if acceptanceWorkloads == nil {
		return nil, status.Error(codes.NotFound, "test Identity workload is not configured")
	}
	identity := acceptanceWorkloads.sandbox.Identity
	return &actionpb.GetActionRequestResponse{ActionRequest: &actionpb.ActionRequest{
		CallerIdentity: &identitypb.Identity{Name: identity.Name, Uid: string(identity.UID)},
	}}, nil
}

func (testActionService) ListActionRequestEvents(context.Context, *actionpb.ListActionRequestEventsRequest) (*actionpb.ListActionRequestEventsResponse, error) {
	return &actionpb.ListActionRequestEventsResponse{}, nil
}

// running is a served Notification Service over the shared database, emptied of earlier tests' subscriptions.
type running struct {
	notifications notificationspb.NotificationsClient
	health        healthpb.HealthClient
	// url is the service's HTTP listener base URL, used for the signed GitHub webhook.
	url        string
	rpcAddress string
	db         *sql.DB
	// actionsToken is the Action Service token file.
	actionsToken string
	// wait returns what serve returned, once it has; stop asks it to stop first.
	wait, stop func() error
}

func testDatabase(t *testing.T) *sql.DB {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.URL)
	return db
}

// testPolicy is the PolicyService of the test that first asked for it, and of every service that test starts: its
// Identities live in its own database, so the workloads and the service under test must share it. The test's cleanup
// ends it. Tests run one at a time.
var testPolicy *policyservice.Fixture

func policyForTest(t *testing.T) *policyservice.Fixture {
	t.Helper()
	if testPolicy == nil {
		testPolicy = policyservice.NewWithWorkloadReader(
			t, testNamespace, peertls.NotificationsURI, peertls.NotificationsURI, []string{testNamespace},
		)
		t.Cleanup(func() { testPolicy = nil })
	}
	return testPolicy
}

// newIdentityWorkload creates a workload running as a new Identity of the test's PolicyService.
func newIdentityWorkload(t *testing.T, name string) workloadauthtesting.Workload {
	t.Helper()
	return workloadauthtesting.NewWorkload(t, kube, policyForTest(t), testNamespace, name)
}

func acceptanceIdentityWorkloads(t *testing.T) *acceptanceWorkloadSet {
	t.Helper()
	if acceptanceWorkloads != nil {
		return acceptanceWorkloads
	}
	create := func(name string) *workloadauthtesting.Workload {
		result := newIdentityWorkload(t, name)
		return &result
	}
	acceptanceWorkloads = &acceptanceWorkloadSet{sandbox: create(sandboxName), other: create(otherName)}
	sandboxUID = string(acceptanceWorkloads.sandbox.Sandbox.UID)
	t.Cleanup(func() { acceptanceWorkloads = nil })
	return acceptanceWorkloads
}

// start serves over a database emptied of earlier tests' subscriptions, with settings for it and fake peers; tune
// adjusts the rest.
func start(t *testing.T, tune func(*config)) running {
	t.Helper()
	if _, err := testDatabase(t).ExecContext(t.Context(), `DELETE FROM subscription`); err != nil {
		t.Fatal(err)
	}
	return restart(t, tune)
}

// restart serves over the rows the database holds: a new process, which only they carry over to.
func restart(t *testing.T, tune func(*config)) running {
	t.Helper()
	db := testDatabase(t)
	tokens := t.TempDir()
	tokenFile := func(name string) string {
		path := filepath.Join(tokens, name)
		if err := os.WriteFile(path, []byte("test-peer-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	actionAddress := grpcserver.ServeRegistered(t, func(s *grpc.Server) { actionpb.RegisterActionServiceServer(s, testActionService{}) })
	dispatcherAddress := grpcserver.ServeRegistered(t, func(s *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServer(s, openingDispatcher{})
	})

	actions, sessionDispatcher := bearerPeers("http://"+actionAddress, tokenFile("actions"), dispatcherAddress, tokenFile("dispatcher"))
	c := config{
		settings: &notificationconfig.Settings{
			Namespace: proto.String(testNamespace), Actions: actions, SessionDispatcher: sessionDispatcher,
			PolicyService: policyServiceSettings(policyForTest(t).Peer()),
		},
		databaseURL: integrationDatabase.URL,
	}
	if tune != nil {
		tune(&c)
	}
	var ca *peertlstesting.CA
	var workloads *acceptanceWorkloadSet
	if c.settings.GetRpc() == nil {
		workloads = acceptanceIdentityWorkloads(t)
		ca = peertlstesting.NewCA(t)
		c.settings.Rpc = spiffeListener("0.0.0.0:8080", ca.IssueWithUsage(t, peertls.NotificationsURI, x509.ExtKeyUsageServerAuth))
	}
	grpcListener := listenertest.Loopback(t)
	httpListener := listenertest.Loopback(t)
	server := grpcserver.StartService(t, callDeadline, func(ctx context.Context) error {
		return serve(ctx, c, grpcListener, httpListener)
	})
	address := grpcListener.Addr().String()
	anonymous := grpcmethods.Anonymous(t, address, c.settings.GetRpc().GetAuth()[0].GetCaFile(), peertls.NotificationsURI)
	calls := grpcmethods.Connections{"": anonymous}
	healthConnection := anonymous
	if ca != nil {
		healthConnection = ca.Connect(t, address, workloads.sandbox.URI, peertls.NotificationsURI)
		calls[sandboxName] = healthConnection
		calls[otherName] = ca.Connect(t, address, workloads.other.URI, peertls.NotificationsURI)
	}
	return running{
		notifications: notificationspb.NewNotificationsClient(calls), health: healthpb.NewHealthClient(healthConnection),
		url: "http://" + httpListener.Addr().String(), rpcAddress: address, db: db, actionsToken: c.settings.GetActions().GetTokenFile(), wait: server.Wait, stop: server.Stop,
	}
}

func asCaller(t *testing.T, name string) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	t.Cleanup(cancel)
	return grpcmethods.Caller(ctx, name)
}

func checkHealth(t *testing.T, client healthpb.HealthClient, service string) (healthpb.HealthCheckResponse_ServingStatus, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	defer cancel()
	response, err := client.Check(ctx, &healthpb.HealthCheckRequest{Service: service})
	return response.GetStatus(), err
}

func TestTheServiceAnswersHealthChecksAndCallsAndStopsWhenTold(t *testing.T) {
	service := start(t, nil)
	for _, check := range []struct {
		service string
		want    healthpb.HealthCheckResponse_ServingStatus
	}{{"", healthpb.HealthCheckResponse_SERVING}, {probes.LivenessService, healthpb.HealthCheckResponse_SERVING}} {
		if got, err := checkHealth(t, service.health, check.service); err != nil || got != check.want {
			t.Errorf("health of %q = %v, %v; want %v", check.service, got, err, check.want)
		}
	}
	if _, err := checkHealth(t, service.health, "test-unknown-service"); status.Code(err) != codes.NotFound {
		t.Errorf("health of an unknown service: %v", err)
	}
	// A call is admitted by its workload Identity and served from the database.
	if _, err := service.notifications.ListSubscriptions(asCaller(t, sandboxName), &notificationspb.ListSubscriptionsRequest{}); err != nil {
		t.Errorf("list subscriptions: %v", err)
	}
	anonymous := asCaller(t, "")
	for name, ctx := range map[string]context.Context{
		"no credentials":       anonymous,
		"unknown bearer":       metadata.AppendToOutgoingContext(anonymous, "authorization", "Bearer test-token-unknown"),
		"workload plus bearer": metadata.AppendToOutgoingContext(asCaller(t, sandboxName), "authorization", "Bearer "+sandboxToken),
	} {
		_, err := service.notifications.ListSubscriptions(ctx, &notificationspb.ListSubscriptionsRequest{})
		if status.Code(err) != codes.Unauthenticated {
			t.Errorf("list subscriptions with %s: %v", name, err)
		}
	}
	if err := service.stop(); !errors.Is(err, context.Canceled) {
		t.Errorf("serve returned %v, want the cancellation that stopped it", err)
	}
	if _, err := checkHealth(t, service.health, ""); err == nil {
		t.Error("the service answered after it stopped")
	}
}

func TestAWorkerThatStopsEndsTheServiceWithoutSayingWhy(t *testing.T) {
	service := start(t, nil)
	_, err := service.notifications.CreateSubscription(asCaller(t, sandboxName), &notificationspb.CreateSubscriptionRequest{
		SessionId: testSession, IdempotencyKey: "test-key",
		Source: &notificationspb.Source{Provider: &notificationspb.Source_Actions{
			Actions: &notificationspb.ActionsSource{RequestId: uuid.NewString()},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// A token the Action Service cannot be read with is no failure of the source to show on the subscription: it
	// stops the worker.
	if err := os.Remove(service.actionsToken); err != nil {
		t.Fatal(err)
	}
	if _, err := service.db.ExecContext(t.Context(), `UPDATE subscription SET next_attempt = now()`); err != nil {
		t.Fatal(err)
	}
	if _, err := service.db.ExecContext(t.Context(), `SELECT pg_notify('agentplane_notification_work', '')`); err != nil {
		t.Fatal(err)
	}
	var stopped workerStopped
	err = service.wait()
	if !errors.As(err, &stopped) {
		t.Fatalf("serve returned %v, want a worker that stopped", err)
	}
	if strings.Contains(err.Error(), service.actionsToken) || !strings.Contains(err.Error(), "*sources.UnclassifiedProviderError") {
		t.Errorf("the failure names the token path or not the source failure's type: %v", err)
	}
	if _, err := checkHealth(t, service.health, ""); err == nil {
		t.Error("the service answered after a worker stopped")
	}
}

// webhookServer starts the service with GitHub configured by an App whose key is generated for the test.
func webhookServer(t *testing.T) running {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return start(t, func(c *config) {
		c.settings.Github = &notificationconfig.GitHub{AppId: proto.Int32(42)}
		c.githubWebhookSecret = webhookKey
		c.githubPrivateKey = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	})
}

func postWebhook(t *testing.T, service running, signature string) int {
	t.Helper()
	body := []byte(`{}`)
	if signature == "" {
		mac := hmac.New(sha256.New, []byte(webhookKey))
		mac.Write(body)
		signature = "sha256=" + hex.EncodeToString(mac.Sum(nil))
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, service.url+"/v1/webhooks/github", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-GitHub-Event", "ping")
	request.Header.Set("X-GitHub-Delivery", uuid.NewString())
	request.Header.Set("X-Hub-Signature-256", signature)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	return response.StatusCode
}

func TestOnlyConfiguredGitHubServesTheSignedWebhookBesideGRPC(t *testing.T) {
	service := webhookServer(t)
	if got := postWebhook(t, service, ""); got != http.StatusAccepted {
		t.Errorf("a signed ping = %d, want 202", got)
	}
	if got := postWebhook(t, service, "sha256="+strings.Repeat("0", 64)); got != http.StatusUnauthorized {
		t.Errorf("a ping with another signature = %d, want 401", got)
	}
	if got, err := checkHealth(t, service.health, ""); err != nil || got != healthpb.HealthCheckResponse_SERVING {
		t.Errorf("gRPC beside the webhook: %v, %v", got, err)
	}
	for _, path := range []string{"/v1/subscriptions", "/openapi.json", "/llms.txt"} {
		response, err := http.Get(service.url + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, response.StatusCode)
		}
	}
	if got := postWebhook(t, start(t, nil), ""); got != http.StatusNotFound {
		t.Errorf("a ping without GitHub configured = %d, want 404", got)
	}
}
