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
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/observerconfig"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/postgres/probes"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

const (
	testAudience  = "test-github-observer"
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

// running is a served GitHub Observer over the shared database, emptied of earlier tests' subscriptions.
type running struct {
	health  healthpb.HealthClient
	callers grpcmethods.Connections
	// url is the service's HTTP listener base URL, used for the signed GitHub webhook.
	url        string
	rpcAddress string
	db         *sql.DB
	// stop asks serve to stop and returns what it returned.
	stop func() error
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
			t, testNamespace, peertls.GitHubObserverURI, peertls.GitHubObserverURI, []string{testNamespace},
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
	peers := peertlstesting.NewCA(t)
	dispatcherAddress := servePeer(t, peers, peertls.SessionDispatcherURI, func(s *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServer(s, openingDispatcher{})
	})

	c := config{
		settings: &observerconfig.Settings{
			Namespace:         proto.String(testNamespace),
			SessionDispatcher: dispatcherPeer(t, peers, dispatcherAddress),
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
		c.settings.Rpc = spiffeListener("0.0.0.0:8080", ca.IssueWithUsage(t, peertls.GitHubObserverURI, x509.ExtKeyUsageServerAuth))
	}
	grpcListener := listenertest.Loopback(t)
	httpListener := listenertest.Loopback(t)
	server := grpcserver.StartService(t, callDeadline, func(ctx context.Context) error {
		return serve(ctx, c, grpcListener, httpListener)
	})
	address := grpcListener.Addr().String()
	anonymous := grpcmethods.Anonymous(t, address, c.settings.GetRpc().GetSpiffe().GetCaFile(), peertls.GitHubObserverURI)
	calls := grpcmethods.Connections{"": anonymous}
	healthConnection := anonymous
	if ca != nil {
		healthConnection = ca.Connect(t, address, workloads.sandbox.URI, peertls.GitHubObserverURI)
		calls["actions"] = ca.Connect(t, address, peertls.ActionsURI, peertls.GitHubObserverURI)
		calls[sandboxName] = healthConnection
		calls[otherName] = ca.Connect(t, address, workloads.other.URI, peertls.GitHubObserverURI)
	}
	return running{
		health:  healthpb.NewHealthClient(healthConnection),
		callers: calls,

		url: "http://" + httpListener.Addr().String(), rpcAddress: address, db: db, stop: server.Stop,
	}
}

// servePeer serves a fake peer with serverURI's SVID from ca, admitting the GitHub Observer's SVID.
func servePeer(t *testing.T, ca *peertlstesting.CA, serverURI string, register func(*grpc.Server)) string {
	t.Helper()
	credentials, err := ca.Issue(t, serverURI).ServerCredentials(peertls.GitHubObserverURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(credentials))
	register(server)
	return grpcserver.Serve(t, server)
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

func TestTheServiceAnswersHealthChecksAndStopsWhenTold(t *testing.T) {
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
	if err := service.stop(); !errors.Is(err, context.Canceled) {
		t.Errorf("serve returned %v, want the cancellation that stopped it", err)
	}
	if _, err := checkHealth(t, service.health, ""); err == nil {
		t.Error("the service answered after it stopped")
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
		c.githubApp = &observerconfig.GitHubApp{AppId: proto.Int32(42)}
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

func TestOnlyActionsCanRequestVisibilityOrNudge(t *testing.T) {
	service := start(t, nil)
	defer service.stop()
	// A malformed target distinguishes reaching the handler from rejection by
	// the admission interceptor without contacting GitHub.
	for caller, conn := range service.callers {
		_, err := readspb.NewGitHubReadsClient(conn).GetRepositoryVisibility(t.Context(), &readspb.Repository{}, grpc.WaitForReady(true))
		_, hintErr := readspb.NewGitHubHintsClient(conn).Nudge(t.Context(), &readspb.RefreshHint{})
		for _, err := range []error{err, hintErr} {
			code := status.Code(err)
			if caller == "actions" {
				if code != codes.InvalidArgument {
					t.Errorf("Actions did not reach handler: %v", err)
				}
			} else if code != codes.Unauthenticated && code != codes.PermissionDenied {
				t.Errorf("caller %q: expected rejection, got %v", caller, err)
			}
		}
	}
}
