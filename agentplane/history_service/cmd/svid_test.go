package main

import (
	"context"
	"crypto/x509"
	"net"
	"path/filepath"
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	session_ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// svidConfig configures History with a verified workload listener and the envtest API.
func svidConfig(t *testing.T, ca *peertlstesting.CA) config {
	t.Helper()
	serving := ca.IssueWithUsage(t, peertls.HistoryIngressURI, x509.ExtKeyUsageServerAuth)
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	err := clientcmd.WriteToFile(clientcmdapi.Config{
		Clusters:  map[string]*clientcmdapi.Cluster{"test": {Server: kube.Config.Host, CertificateAuthorityData: kube.Config.CAData}},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{"test": {ClientCertificateData: kube.Config.CertData, ClientKeyData: kube.Config.KeyData}},
		Contexts:  map[string]*clientcmdapi.Context{"test": {Cluster: "test", AuthInfo: "test"}}, CurrentContext: "test",
	}, kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	c := defaultConfig()
	c.DatabaseURL = integrationDatabase.URL
	c.Kubeconfig = kubeconfig
	c.RPC.TLS = &listener.TLS{CertFile: serving.CertFile, KeyFile: serving.KeyFile}
	c.RPC.Auth = []*listener.SPIFFEAuth{
		{CAFile: serving.CAFile},
	}
	c.ReaderServiceCallers = []string{peertls.AppURI}
	c.Ingress.WriterNamespaces = []string{"test-sandbox-namespace"}
	c.FoldIntervalSeconds = 3600
	return c
}

// startWithSVIDs serves History with workload certificates from ca enabled on its listener.
func startWithSVIDs(t *testing.T, ca *peertlstesting.CA, policy *policyservicetesting.Fixture, tune func(*config)) running {
	t.Helper()
	return startWithIdentities(t, ca, newRunner(t, policy), policy.View(), tune)
}

// newRunner creates, through policy, the Identity workload that pushes to History.
func newRunner(t *testing.T, policy *policyservicetesting.Fixture) workloadauthtesting.IdentityWorkload {
	t.Helper()
	return workloadauthtesting.NewIdentityWorkload(t, kube, policy, "test-sandbox-namespace", "history-runner-"+uuid.NewString()[:8])
}

// startWithIdentities is startWithSVIDs resolving Identities through identities.
func startWithIdentities(t *testing.T, ca *peertlstesting.CA, workload workloadauthtesting.IdentityWorkload, identities identityView, tune func(*config)) running {
	t.Helper()
	c := svidConfig(t, ca)
	if tune != nil {
		tune(&c)
	}
	var policyClient policypb.PolicyServiceClient
	if c.ResolveWorkloadsViaPolicyService {
		connection, err := c.PolicyService.Dial()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = connection.Close() })
		policyClient = policypb.NewPolicyServiceClient(connection)
	}
	rpcListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, c, rpcListener, policyClient, identities) }()
	var stopped bool
	stop := func() error {
		if stopped {
			return nil
		}
		stopped = true
		cancel()
		select {
		case err := <-served:
			return err
		case <-time.After(callDeadline):
			return context.DeadlineExceeded
		}
	}
	t.Cleanup(func() { _ = stop() })
	readerSecurity, err := ca.Issue(t, peertls.AppURI).ClientCredentials(peertls.HistoryIngressURI)
	if err != nil {
		t.Fatal(err)
	}
	readerConnection, err := grpc.NewClient(rpcListener.Addr().String(), grpc.WithTransportCredentials(readerSecurity))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readerConnection.Close() })
	runnerConnection, err := ca.Issue(t, workload.URI).ClientCredentials(peertls.HistoryIngressURI)
	if err != nil {
		t.Fatal(err)
	}
	ingressConnection, err := grpc.NewClient(rpcListener.Addr().String(), grpc.WithTransportCredentials(runnerConnection))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ingressConnection.Close() })
	return running{
		rpcAddress: rpcListener.Addr().String(),
		reads:      historypb.NewHistoryServiceClient(readerConnection),
		health:     healthpb.NewHealthClient(readerConnection),
		ingress:    session_ingresspb.NewSessionJournalIngressClient(ingressConnection),
		runner:     &identitypb.Identity{Name: workload.Identity.Name, Uid: string(workload.Identity.UID)},
		stop:       stop,
	}
}

// svidConnection dials service presenting a certificate for a workload URI.
func svidConnection(t *testing.T, ca *peertlstesting.CA, service running, uri string) *grpc.ClientConn {
	t.Helper()
	security, err := ca.Issue(t, uri).ClientCredentials(peertls.HistoryIngressURI)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(service.rpcAddress, grpc.WithTransportCredentials(security))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestSharedListenerPreservesHistoryReadAndWriterPolicies(t *testing.T) {
	policy, _ := workloadauthtesting.PolicyWithWorkloadReader(t, kube, testPolicyNamespace, peertls.HistoryIngressURI, peertls.HistoryIngressURI, []string{"test-sandbox-namespace"})
	workload := workloadauthtesting.NewIdentityWorkload(t, kube, policy, "test-sandbox-namespace", "svid-"+uuid.NewString()).Workload
	ca := peertlstesting.NewCA(t)
	service := startWithSVIDs(t, ca, policy, func(c *config) {
		c.PolicyService = policy.Peer()
		c.ResolveWorkloadsViaPolicyService = true
	})
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	defer cancel()
	_, err := service.reads.GetSessionSummary(ctx, &historypb.GetSessionSummaryRequest{SessionId: uuid.NewString()})
	// The explicitly granted App SVID reads through the shared production listener.
	if status.Code(err) != codes.NotFound {
		t.Fatalf("backend reader: %v", err)
	}
	conn := svidConnection(t, ca, service, workload.URI)
	_, err = historypb.NewHistoryServiceClient(conn).GetSessionSummary(ctx, &historypb.GetSessionSummaryRequest{SessionId: uuid.NewString()})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("an Identity SVID read outside its retained Sessions: %v", err)
	}
	journal := session_ingresspb.NewSessionJournalIngressClient(conn)
	push, err := journal.Push(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sessionID := uuid.NewString()
	if err := push.Send(&session_ingresspb.PushFrame{Frame: &session_ingresspb.PushFrame_Announce{Announce: &sessionpb.Attached{SessionId: sessionID}}}); err != nil {
		t.Fatal(err)
	}
	if err := push.Send(&session_ingresspb.PushFrame{Frame: &session_ingresspb.PushFrame_Entry{Entry: journalEntry(1)}}); err != nil {
		t.Fatal(err)
	}
	for {
		ack, err := push.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if ack.GetCursor() == 1 {
			break
		}
	}
	for name, attempt := range map[string]context.Context{
		"mixed bearer": metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+readerToken),
		"delegation":   metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, "forged"),
	} {
		stream, err := journal.Push(attempt)
		if err != nil {
			t.Fatal(err)
		}
		_, err = stream.Recv()
		if status.Code(err) != codes.Unauthenticated {
			t.Fatalf("%s: %v", name, err)
		}
	}
	noClientCertificate, err := (&peertls.ClientTLS{CAFile: ca.RootFile, ServerURI: peertls.HistoryIngressURI}).Credentials()
	if err != nil {
		t.Fatal(err)
	}
	bareConnection, err := grpc.NewClient(service.rpcAddress, grpc.WithTransportCredentials(noClientCertificate))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bareConnection.Close() })
	barePush, err := session_ingresspb.NewSessionJournalIngressClient(bareConnection).Push(
		metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+writerToken),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := barePush.Recv(); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bearer-only Push: %v", err)
	}
}

const testPolicyNamespace = "test-policies"

// newPolicyFixture serves PolicyService over the test API server's Identities in testPolicyNamespace.
func newPolicyFixture(t *testing.T) *policyservicetesting.Fixture {
	t.Helper()
	return policyservicetesting.NewFromConfig(t, kube.Config, testPolicyNamespace, peertls.HistoryIngressURI)
}

// testIdentities is the current PolicyService view of Identities in testPolicyNamespace.
func testIdentities(t *testing.T) identityView {
	t.Helper()
	return newPolicyFixture(t).View()
}

// gatedIdentities becomes current when current closes.
type gatedIdentities struct {
	identityView
	current <-chan struct{}
}

func (g gatedIdentities) WaitCurrent(ctx context.Context) error {
	select {
	case <-g.current:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// A workload that connects the moment History reports SERVING must find its Identity view current, so History
// reports NOT_SERVING until the view is.
func TestTheServiceIsNotServingUntilItsIdentityViewIsCurrent(t *testing.T) {
	current := make(chan struct{})
	policy := newPolicyFixture(t)
	runner := newRunner(t, policy)
	service := startWithIdentities(t, peertlstesting.NewCA(t), runner, gatedIdentities{policy.View(), current}, nil)
	ctx, cancel := context.WithCancel(callContext(t))
	defer cancel()
	watch := watchHealth(ctx, t, service, "")
	if first, err := watch.Recv(); err != nil || first.GetStatus() != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Fatalf("before its Identity view is current: %v, %v; want NOT_SERVING", first, err)
	}
	close(current)
	awaitHealth(t, watch, healthpb.HealthCheckResponse_SERVING)
}

// An Identity SVID reads exactly the Sessions retained as executing as its Identity incarnation: not
// another Identity's, and not its predecessor's once a same-named successor replaces it.
func TestAnIdentitySVIDReadsTheSessionsItsIdentityExecuted(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	policy := newPolicyFixture(t)
	first := workloadauthtesting.NewIdentityWorkload(t, kube, policy, "test-sandbox-namespace", "test-first-"+uuid.NewString()[:8])
	other := workloadauthtesting.NewIdentityWorkload(t, kube, policy, "test-sandbox-namespace", "test-other-"+uuid.NewString()[:8])
	runner := newRunner(t, policy)
	service := startWithIdentities(t, ca, runner, policy.View(), nil)
	firstConnection := svidConnection(t, ca, service, first.URI)
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	defer cancel()

	sessionID := uuid.New()
	push, err := session_ingresspb.NewSessionJournalIngressClient(firstConnection).Push(ctx)
	if err != nil {
		t.Fatal(err)
	}
	announce := &sessionpb.Attached{
		SessionId:         sessionID.String(),
		ExecutionIdentity: &identitypb.Identity{Name: first.Identity.Name, Uid: string(first.Identity.UID)},
	}
	for _, frame := range []*session_ingresspb.PushFrame{
		{Frame: &session_ingresspb.PushFrame_Announce{Announce: announce}},
		{Frame: &session_ingresspb.PushFrame_Entry{Entry: journalEntry(1)}},
	} {
		if err := push.Send(frame); err != nil {
			t.Fatal(err)
		}
	}
	for acknowledged := uint64(0); acknowledged < 1; {
		ack, err := push.Recv()
		if err != nil {
			t.Fatalf("the Environment Runtime's push ended unacknowledged: %v", err)
		}
		acknowledged = ack.GetCursor()
	}

	read := func(connection *grpc.ClientConn) error {
		_, err := historypb.NewHistoryServiceClient(connection).ReadSessionEvents(ctx, &historypb.ReadSessionEventsRequest{SessionId: sessionID.String(), Limit: 10})
		return err
	}
	if err := read(firstConnection); err != nil {
		t.Fatalf("an Identity could not read the Session it executed: %v", err)
	}
	if err := read(svidConnection(t, ca, service, other.URI)); status.Code(err) != codes.NotFound {
		t.Fatalf("another Identity read the Session: %v", err)
	}

	successorIdentity := policy.ReplaceIdentityAndWait(t, auth.Identity{Name: first.Identity.Name, UID: string(first.Identity.UID)})
	successor := successorIdentity
	successorWorkload := workloadauthtesting.RunAs(t, workloadauthtesting.NewWorkload(t, kube, policy, "test-sandbox-namespace", "test-successor-"+uuid.NewString()[:8]), successor)
	// The view has the successor, so its credential is authenticated and reads nothing of its predecessor's.
	if err := read(svidConnection(t, ca, service, successorWorkload.URI)); status.Code(err) != codes.NotFound {
		t.Fatalf("a same-named successor Identity read its predecessor's Session: %v", err)
	}
}

// Exercise the production listener wiring, not a test-owned TLS server. Service certificates
// prove the peer while the read allowlist remains the authority for each method.
func TestSharedListenerAdmitsOnlyGrantedServiceReaders(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	service := startWithSVIDs(t, ca, newPolicyFixture(t), func(c *config) {
		c.ReaderServiceCallers = []string{peertls.AppURI}
	})
	for _, attempt := range []struct {
		name   string
		uri    string
		bearer bool
		want   codes.Code
	}{
		{"granted App", peertls.AppURI, false, codes.NotFound},
		{"ungranted service", peertls.NotificationsURI, false, codes.PermissionDenied},
		{"mixed bearer cannot rescue ungranted peer", peertls.NotificationsURI, true, codes.Unauthenticated},
	} {
		t.Run(attempt.name, func(t *testing.T) {
			leaf := ca.Issue(t, attempt.uri)
			security, err := (&peertls.ClientTLS{
				CAFile: leaf.CAFile, ServerURI: peertls.HistoryIngressURI,
				CertFile: leaf.CertFile, KeyFile: leaf.KeyFile, ClientURI: attempt.uri,
			}).Credentials()
			if err != nil {
				t.Fatal(err)
			}
			conn, err := grpc.NewClient(service.rpcAddress, grpc.WithTransportCredentials(security))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
			defer cancel()
			if attempt.bearer {
				ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+readerToken)
			}
			_, err = historypb.NewHistoryServiceClient(conn).GetSessionSummary(ctx, &historypb.GetSessionSummaryRequest{SessionId: uuid.NewString()})
			if status.Code(err) != attempt.want {
				t.Fatalf("service reader: got %v, want %v", err, attempt.want)
			}
		})
	}
}
