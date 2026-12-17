package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/migrations"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	processConfigEnv = "DUCKTAPE_NOTIFICATION_PROCESS_CONFIG"
	testNamespace    = "notification-process-test"
)

// processConfig is the explicit test-only boundary between the owning fixture and the child service process.
type processConfig struct {
	DatabaseURL string `json:"database_url"`
	Namespace   string `json:"namespace"`
	// The Go test owns a live PolicyService so it can rotate the caller's credential.
	// The Python test asks the child to register the URI from its caller certificate in a local PolicyService.
	PolicyService    identitycache.Peer `json:"policy_service"`
	Owner            model.Identity     `json:"owner"`
	LocalWorkloadURI string             `json:"local_workload_uri,omitempty"`
	ServerCertFile   string             `json:"server_cert_file"`
	ServerKeyFile    string             `json:"server_key_file"`
	ClientCAFile     string             `json:"client_ca_file"`
}

type seededSubscription struct {
	ID             string `json:"id"`
	IdempotencyKey string `json:"idempotency_key"`
	RequestID      string `json:"request_id"`
}

type processReady struct {
	Address      string             `json:"grpc_address"`
	Subscription seededSubscription `json:"subscription"`
}

// Only the process hosting PolicyService needs a PostgreSQL container here.
// The Go parent gives the driver both endpoints. Python supplies its own Notification
// database and asks the driver to host PolicyService.
func processPostgres(t *testing.T) *postgres.Database {
	t.Helper()
	database, err := postgres.Start(t.Context(), postgres.NoMigrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Errorf("stop PostgreSQL fixture: %v", err)
		}
	})
	return database
}

func processPolicy(t *testing.T, databaseURL, namespace string) *policyservice.Fixture {
	t.Helper()
	return policyservice.NewAPIOnlyWithWorkloadReader(
		t, databaseURL, namespace, []string{peertls.NotificationsURI}, nil, peertlstesting.NewCA(t),
		peertls.NotificationsURI, []string{namespace},
	)
}

func TestProductionNotificationProcessListsOwnedSubscription(t *testing.T) {
	database := processPostgres(t)
	databaseURL := database.Clone(t)
	if err := migrations.Up(t.Context(), postgres.Open(t, databaseURL)); err != nil {
		t.Fatal(err)
	}
	policy := processPolicy(t, database.URL, testNamespace)
	apiServer := kubeapiserver.StartForTest(t)
	workload := workloadauthtesting.NewWorkload(t, apiServer, policy, testNamespace, "notification-owner")

	ca := peertlstesting.NewCA(t)
	serverTLS := ca.IssueWithUsage(t, peertls.NotificationsURI, x509.ExtKeyUsageServerAuth)

	driverConfigPath := filepath.Join(t.TempDir(), "notification-process.json")
	encodedConfig, err := json.Marshal(processConfig{
		DatabaseURL:    databaseURL,
		Namespace:      testNamespace,
		PolicyService:  policy.Peer(),
		ServerCertFile: serverTLS.CertFile,
		ServerKeyFile:  serverTLS.KeyFile,
		ClientCAFile:   ca.RootFile,
		Owner:          model.Identity{Name: workload.Identity.Name, UID: string(workload.Identity.UID)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(driverConfigPath, encodedConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	process := startNotificationProcess(t, driverConfigPath)
	// Use client-only leaves for every caller and retain the original connection across rotation.
	connect := func(uri string) notificationspb.NotificationsClient {
		t.Helper()
		creds, err := ca.IssueWithUsage(t, uri, x509.ExtKeyUsageClientAuth).ClientCredentials(peertls.NotificationsURI)
		if err != nil {
			t.Fatal(err)
		}
		connection, err := grpc.NewClient(process.ready.Address, grpc.WithTransportCredentials(creds))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := connection.Close(); err != nil {
				t.Errorf("close Notification Service client: %v", err)
			}
		})
		return notificationspb.NewNotificationsClient(connection)
	}
	list := func(client notificationspb.NotificationsClient, timeout time.Duration) (*notificationspb.ListSubscriptionsResponse, error) {
		ctx, cancel := context.WithTimeout(t.Context(), timeout)
		defer cancel()
		return client.ListSubscriptions(ctx, &notificationspb.ListSubscriptionsRequest{})
	}

	client := connect(workload.URI)
	var listed *notificationspb.ListSubscriptionsResponse
	deadline := time.Now().Add(20 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		listed, lastErr = list(client, 2*time.Second)
		if lastErr == nil {
			break
		}
		select {
		case <-process.done:
			t.Fatalf("Notification Service process exited before ListSubscriptions succeeded: %v; stderr artifact: %s", process.waitErr, process.stderrPath)
		case <-time.After(100 * time.Millisecond):
		}
	}
	if lastErr != nil {
		t.Fatalf("ListSubscriptions over the caller SVID: %v; stderr artifact: %s", lastErr, process.stderrPath)
	}
	process.ready.Subscription.checkListed(t, listed)

	unknown, err := (workloadid.ID{Namespace: testNamespace, Name: "unknown-owner", CredentialID: workload.Record.Status.CredentialID}).URI()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := list(connect(unknown), 5*time.Second); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("an unrecorded trusted SVID got %v, want Unauthenticated", err)
	}

	rotatedURI := workload.Issue(t, strings.ReplaceAll(uuid.NewString(), "-", ""))
	if _, err := list(client, 5*time.Second); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("rotated workload credential still accepted its old SVID: %v", err)
	}
	rotated, err := list(connect(rotatedURI), 5*time.Second)
	if err != nil {
		t.Fatalf("ListSubscriptions with the rotated SVID: %v", err)
	}
	process.ready.Subscription.checkListed(t, rotated)
}

func (want seededSubscription) checkListed(t *testing.T, listed *notificationspb.ListSubscriptionsResponse) {
	t.Helper()
	if len(listed.GetSubscriptions()) != 1 {
		t.Fatalf("ListSubscriptions returned %d subscriptions, want the one preseeded row", len(listed.GetSubscriptions()))
	}
	row := listed.GetSubscriptions()[0]
	got := seededSubscription{ID: row.GetId(), IdempotencyKey: row.GetIdempotencyKey(), RequestID: row.GetSource().GetActions().GetRequestId()}
	if got != want {
		t.Fatalf("ListSubscriptions returned %+v, want owned row %+v", got, want)
	}
}

// TestNotificationProcessDriver runs only in the child copy of this test binary. Missing configuration is a test
// failure, so this driver cannot silently skip when someone targets it directly.
func TestNotificationProcessDriver(t *testing.T) {
	path := os.Getenv(processConfigEnv)
	if path == "" {
		t.Fatalf("%s is required", processConfigEnv)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	var input processConfig
	if err := decoder.Decode(&input); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		t.Fatalf("driver configuration must contain one JSON object, got trailing decode error %v", err)
	}
	for name, value := range map[string]string{
		"database_url": input.DatabaseURL, "namespace": input.Namespace,
		"server_cert_file": input.ServerCertFile, "server_key_file": input.ServerKeyFile,
		"client_ca_file": input.ClientCAFile,
	} {
		if strings.TrimSpace(value) == "" {
			t.Fatalf("driver configuration field %q is required", name)
		}
	}

	// Actions and Dispatcher connect lazily. The seeded row is not due for delivery.
	peers := peertlstesting.NewCA(t)
	policyService, owner := input.PolicyService, input.Owner
	if input.LocalWorkloadURI != "" {
		policyService, owner = localProcessPolicyService(t, input.Namespace, input.LocalWorkloadURI)
	}
	policyTLS := policyService.TLS
	c := config{
		settings: &notificationconfig.Settings{
			Namespace: proto.String(input.Namespace),
			Rpc: &listenerconfig.Listener{
				ListenAddress: proto.String("127.0.0.1:0"),
				Tls:           &listenerconfig.TLS{CertFile: proto.String(input.ServerCertFile), KeyFile: proto.String(input.ServerKeyFile)},
				Auth:          []*listenerconfig.Auth{{Mode: proto.String(listener.SPIFFE), CaFile: proto.String(input.ClientCAFile)}},
			},
			Actions: &notificationconfig.Actions{
				Url: proto.String("http://127.0.0.1:1"),
				Tls: peertlstesting.ClientTLSConfig(peers.IssueClientTLS(t, peertls.NotificationsURI, peertls.ActionsURI)),
			},
			SessionDispatcher: &notificationconfig.SessionDispatcher{
				Target: proto.String("127.0.0.1:1"),
				Tls:    peertlstesting.ClientTLSConfig(peers.IssueClientTLS(t, peertls.NotificationsURI, peertls.SessionDispatcherURI)),
			},
			PolicyService: &peertlsconfig.PolicyServicePeer{
				Target: proto.String(policyService.Target),
				Tls: &peertlsconfig.ClientTLS{
					CaFile: proto.String(policyTLS.CAFile), ServerUri: proto.String(policyTLS.ServerURI),
					CertFile: proto.String(policyTLS.CertFile), KeyFile: proto.String(policyTLS.KeyFile),
					ClientUri: proto.String(policyTLS.ClientURI),
				},
			},
		},
		databaseURL: input.DatabaseURL,
	}
	if err := protosettings.Validate(c.settings); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(owner.Name) == "" || strings.TrimSpace(owner.UID) == "" {
		t.Fatal("the subscription owner needs a name and UID")
	}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}

	seeded := seedSubscription(t, c, owner)

	grpcListener, err := net.Listen("tcp", c.settings.GetRpc().GetListenAddress())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = grpcListener.Close() })
	httpListener := listenertest.Loopback(t)
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Announce the bound listener. The caller's first ListSubscriptions establishes service readiness.
	if err := json.NewEncoder(os.Stdout).Encode(processReady{Address: grpcListener.Addr().String(), Subscription: seeded}); err != nil {
		t.Fatal(err)
	}
	if err := serve(ctx, c, grpcListener, httpListener); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func seedSubscription(t *testing.T, c config, owner model.Identity) seededSubscription {
	t.Helper()
	db := postgres.Open(t, c.databaseURL)
	requestID := uuid.New()
	idempotencyKey := "notification-process-" + uuid.NewString()
	created, err := subscriptionstore.New(db, transaction.New(db), c.quotas()).Subscribe(t.Context(), subscriptionstore.Owner{
		Identity: owner,
	}, sourceadapter.Subscribe{
		SessionID:      "notification-process-" + uuid.NewString(),
		IdempotencyKey: idempotencyKey,
		Source:         sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: requestID}),
		LifetimeDays:   7,
	}, sourceadapter.ActionsAuthorization{})
	if err != nil {
		t.Fatal(err)
	}
	// Keep the real row listable without letting the worker call an absent Action Service.
	if _, err := db.ExecContext(t.Context(), `UPDATE subscription SET next_attempt = now() + interval '1 hour' WHERE id = $1`, created.ID); err != nil {
		t.Fatal(err)
	}
	return seededSubscription{ID: created.ID.String(), IdempotencyKey: created.IdempotencyKey, RequestID: requestID.String()}
}

func localProcessPolicyService(t *testing.T, namespace, uri string) (identitycache.Peer, model.Identity) {
	t.Helper()
	id, err := workloadid.Parse(uri)
	if err != nil {
		t.Fatal(err)
	}
	if id.Namespace != namespace {
		t.Fatalf("local workload namespace %q differs from service namespace %q", id.Namespace, namespace)
	}
	policy := processPolicy(t, processPostgres(t).URL, namespace)
	identity := policy.CreateIdentityAndWait(t, id.Name)
	binding := &workloadapi.Binding{PodUID: "notification-process-pod"}
	workload := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: id.Name},
		Spec: workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{
			Identity: &workloadapi.IdentitySubject{Name: identity.Name, UID: types.UID(identity.UID)},
		}, Binding: binding},
		Status: workloadapi.WorkloadCredentialStatus{
			CredentialID: id.CredentialID, URI: uri,
			AcceptedBinding: binding,
		},
	}
	policy.RegisterWorkload(t, workload)
	return policy.Peer(), model.Identity{Name: identity.Name, UID: identity.UID}
}

type childProcess struct {
	command    *exec.Cmd
	stdout     io.ReadCloser
	done       chan struct{}
	waitErr    error
	stderrPath string
	ready      processReady
	test       *testing.T
}

func startNotificationProcess(t *testing.T, configPath string) *childProcess {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^TestNotificationProcessDriver$")
	// In case a package checks cluster discovery during initialization, clear it before exec.
	command.Env = append(os.Environ(), processConfigEnv+"="+configPath,
		"KUBECONFIG="+filepath.Join(t.TempDir(), "missing-kubeconfig"),
		"KUBERNETES_SERVICE_HOST=", "KUBERNETES_SERVICE_PORT=",
	)
	outputsDir := os.Getenv("TEST_UNDECLARED_OUTPUTS_DIR")
	if outputsDir == "" {
		outputsDir = t.TempDir()
	}
	stderrPath := filepath.Join(outputsDir, "notification-process-"+uuid.NewString()+".stderr")
	stderr, err := os.Create(stderrPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stderr.Close() })
	command.Stderr = stderr

	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	process := &childProcess{command: command, stdout: stdout, done: make(chan struct{}), stderrPath: stderrPath, test: t}
	t.Cleanup(process.stop)
	ready := make(chan error, 1)
	go func() {
		// Wait closes StdoutPipe. Read the announcement and drain any test output before reaping the child.
		reader := bufio.NewReader(stdout)
		line, err := reader.ReadBytes('\n')
		if err == nil {
			err = json.Unmarshal(line, &process.ready)
		}
		if err != nil {
			_, _ = stderr.Write(line)
		}
		ready <- err
		_, _ = io.Copy(stderr, reader)
		process.waitErr = command.Wait()
		close(process.done)
	}()
	select {
	case err := <-ready:
		if err != nil {
			t.Fatalf("read Notification Service readiness: %v; stderr artifact: %s", err, stderrPath)
		}
		if process.ready.Address == "" || process.ready.Subscription.ID == "" {
			t.Fatalf("missing Notification Service address or subscription ID; stderr artifact: %s", stderrPath)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("Notification Service driver did not report its listener; stderr artifact: %s", stderrPath)
	}
	return process
}

func (p *childProcess) stop() {
	if err := p.command.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		p.test.Errorf("signal Notification Service child to stop: %v", err)
		_ = p.command.Process.Kill()
	}
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		_ = p.command.Process.Kill()
		_ = p.stdout.Close() // A descendant could still hold the write end.
		<-p.done
		p.test.Errorf("Notification Service child did not stop after SIGTERM; stderr artifact: %s", p.stderrPath)
	}
	if p.waitErr != nil {
		p.test.Errorf("Notification Service child exited with an error: %v; stderr artifact: %s", p.waitErr, p.stderrPath)
	}
}
