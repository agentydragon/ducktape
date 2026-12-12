package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	egressadminpb "github.com/agentydragon/ducktape/agentplane/egress/api/admin/egress_adminpb"
	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/admin"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/history"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const testAudience = "test-audience"

var (
	api *kubeapiserver.Server
	// testToken proves the ServiceAccount test-ns/test-app for testAudience.
	testToken string
)

func TestMain(m *testing.M) {
	os.Exit(policyservice.RunTests(func() int {
		return kubeapiserver.Run(m, func(server *kubeapiserver.Server) (err error) {
			api = server
			testToken, err = server.WorkloadToken(context.Background(), auth.Account{Namespace: "test-ns", Name: "test-app"}, testAudience)
			return err
		})
	}))
}

type reviewTransport struct {
	next    http.RoundTripper
	reviews *atomic.Int32
}

func (r reviewTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method == http.MethodPost && request.URL.Path == "/apis/authentication.k8s.io/v1/tokenreviews" {
		r.reviews.Add(1)
	}
	return r.next.RoundTrip(request)
}

type noDecisions struct{}

func (noDecisions) Recent(context.Context, decision.Subject) ([]decision.Record, error) {
	return []decision.Record{}, nil
}

func (noDecisions) ByEventIDs(context.Context, []uuid.UUID) ([]decision.Record, error) {
	return []decision.Record{}, nil
}

func (noDecisions) Readable(context.Context) error { return nil }

func (noDecisions) Window() history.Window {
	return history.Window{Retention: 24 * time.Hour, Capacity: history.MaxCapacity}
}

// quietChanges reports once on subscribing and then nothing.
type quietChanges struct{}

func (quietChanges) Follow(ctx context.Context, _ decision.Subject, changed func(history.Change) error) error {
	if err := changed(history.Initial{}); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

type readyIndex struct{}

func (readyIndex) Status() watchhealth.Status {
	return watchhealth.Status{Available: true, Synced: true}
}

type idleHistory struct{}

func (idleHistory) Health() history.Health {
	available := true
	return history.Health{Available: &available}
}

// testRulesAuth authenticates Rules callers by SVID; a plaintext admin listener carries none.
func testRulesAuth(t *testing.T) (*identity.Authenticator, *policy.Index) {
	t.Helper()
	forward := testForward(t, peertesting.NewCA(t))
	return rulesAuthenticator(t, forward, testWorkloads(t).resolver), policy.NewIndex()
}

func testForward(t *testing.T, ca *peertesting.CA) listener.Config {
	t.Helper()
	proxySVID := ca.Issue(t, peertls.EgressProxyURI)
	return listener.Config{
		ListenAddress: "127.0.0.1:0",
		TLS:           &listener.TLS{CertFile: proxySVID.CertFile, KeyFile: proxySVID.KeyFile},
		Auth:          []*listener.SPIFFEAuth{{CAFile: ca.RootFile}},
	}
}

func rulesAuthenticator(t *testing.T, forward listener.Config, records resolver.PeerResolver) *identity.Authenticator {
	t.Helper()
	authentication, err := identity.NewAuthenticator(forward, records)
	if err != nil {
		t.Fatal(err)
	}
	return authentication
}

func serveAdminTLS(t *testing.T, ca *peertesting.CA, caller string, records resolver.PeerResolver, index *policy.Index) (string, func()) {
	t.Helper()
	forward := testForward(t, ca)
	server, err := newAdminServer(config{
		Forward: forward, AdminGRPCServiceCallers: []string{caller},
	}, admin.ServiceOptions{
		Decisions: noDecisions{}, Changes: quietChanges{}, HistoryHealth: idleHistory{}, Index: readyIndex{},
	}, rulesAuthenticator(t, forward, records), index)
	if err != nil {
		t.Fatal(err)
	}
	return serveAdmin(t, server)
}

// serveAdmin exercises the production drain path, including when a test
// stops the server with a watch still open. Cleanup also runs on early failure.
func serveAdmin(t *testing.T, server *adminServer) (address string, shutdown func()) {
	t.Helper()
	bound, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- serving("admin", server.Serve(bound)) }()
	shutdown = sync.OnceFunc(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			t.Errorf("admin shutdown: %v", err)
		}
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("admin server exited with %v", err)
			}
		case <-ctx.Done():
			t.Errorf("waiting for admin server to stop: %v", ctx.Err())
		}
	})
	t.Cleanup(shutdown)
	return bound.Addr().String(), shutdown
}

func requireServing(t *testing.T, conn *grpc.ClientConn) {
	t.Helper()
	probe, err := healthpb.NewHealthClient(conn).Check(t.Context(), &healthpb.HealthCheckRequest{})
	if err != nil || probe.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("health probe: %v, %v", probe, err)
	}
}

func requireAdminOnly(t *testing.T, conn *grpc.ClientConn) {
	t.Helper()
	requireServing(t, conn)
	health, err := egressadminpb.NewEgressAdminClient(conn).GetHealth(t.Context(), &egressadminpb.GetHealthRequest{})
	if err != nil || !health.GetReady() {
		t.Fatalf("admin health: %v, %v", health, err)
	}
	if _, err := egressrulespb.NewEgressRulesClient(conn).GetRules(t.Context(), &egressrulespb.GetRulesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("service peer rules access: %v, want PermissionDenied", err)
	}
}

func TestAdminServicePeerTLSIsMethodScopedAndRejectsBearerAccess(t *testing.T) {
	ca := peertesting.NewCA(t)
	valid, err := api.TokenReviews().Create(t.Context(), &authenticationv1.TokenReview{
		Spec: authenticationv1.TokenReviewSpec{Token: testToken, Audiences: []string{testAudience}},
	}, metav1.CreateOptions{})
	if err != nil || !valid.Status.Authenticated {
		t.Fatalf("legacy bearer is not valid: review=%v, err=%v", valid, err)
	}
	// Count TokenReview requests from the live workload resolver.
	// A valid legacy bearer must never trigger TokenReview, even without a certificate.
	var reviews atomic.Int32
	kubeConfig := rest.CopyConfig(api.Config)
	kubeConfig.Wrap(func(transport http.RoundTripper) http.RoundTripper {
		return reviewTransport{next: transport, reviews: &reviews}
	})
	policyScheme := runtime.NewScheme()
	if err := policyapi.AddToScheme(policyScheme); err != nil {
		t.Fatal(err)
	}
	identityObjects, err := client.NewWithWatch(kubeConfig, client.Options{Scheme: policyScheme})
	if err != nil {
		t.Fatal(err)
	}
	policies := policyservice.New(t, identityObjects, testPolicyNS, peertls.SessionsURI)
	records := policies.WorkloadResolver(t, []string{"test-ns"}, policies.View())
	address, _ := serveAdminTLS(t, ca, peertls.ActionsURI, records, policy.NewIndex())

	dial := func(t *testing.T, tlsConfig *tls.Config) *grpc.ClientConn {
		t.Helper()
		connection, err := grpc.NewClient(address, grpc.WithNoProxy(), grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = connection.Close() })
		return connection
	}
	serviceTLS := func(serviceID string) *tls.Config {
		clientSVID := ca.Issue(t, serviceID)
		config, err := clientSVID.ClientTLSConfig(peertls.EgressProxyURI)
		if err != nil {
			t.Fatal(err)
		}
		return config
	}

	allowed := dial(t, serviceTLS(peertls.ActionsURI))
	requireAdminOnly(t, allowed)
	if _, err := egressadminpb.NewEgressAdminClient(allowed).GetHealth(
		metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+testToken),
		&egressadminpb.GetHealthRequest{},
	); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("service certificate was combined with a bearer: %v", err)
	}

	unlisted := dial(t, serviceTLS(peertls.NotificationsURI))
	if _, err := egressadminpb.NewEgressAdminClient(unlisted).GetHealth(t.Context(), &egressadminpb.GetHealthRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unlisted service peer called EgressAdmin: %v", err)
	}

	bearerTLS, err := (peertls.ClientTLS{CAFile: ca.RootFile, ServerURI: peertls.EgressProxyURI}).TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	bearer := dial(t, bearerTLS)
	requireServing(t, bearer)
	for _, method := range grpcmethods.Of(egressadminpb.EgressAdmin_ServiceDesc) {
		if err := method.Call(metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+testToken), bearer); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("%s accepted a valid legacy bearer without a certificate: %v", method.Name, err)
		}
	}

	untrustedCA := peertesting.NewCA(t)
	untrustedSVID := untrustedCA.Issue(t, peertls.ActionsURI)
	untrustedLeaf, err := tls.LoadX509KeyPair(untrustedSVID.CertFile, untrustedSVID.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	// Reuse the legitimate server's verifier and force the invalid client leaf to be offered.
	var offered atomic.Bool
	untrustedTLS := bearerTLS.Clone()
	untrustedTLS.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		offered.Store(true)
		return &untrustedLeaf, nil
	}
	// The public probe succeeds without a certificate. Isolate certificate
	// verification from the bearer and per-method checks below.
	untrusted := dial(t, untrustedTLS)
	if _, err := healthpb.NewHealthClient(untrusted).Check(t.Context(), &healthpb.HealthCheckRequest{}); err == nil {
		t.Fatal("public health probe accepted an untrusted client certificate")
	}
	if !offered.Load() {
		t.Fatal("health probe failed before offering the test certificate")
	}
	// Use a new connection so the previous handshake failure cannot mask this check.
	mixed := dial(t, untrustedTLS)
	withToken := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+testToken)
	if _, err := egressadminpb.NewEgressAdminClient(mixed).GetHealth(withToken, &egressadminpb.GetHealthRequest{}); err == nil {
		t.Fatal("service certificate from an untrusted CA was admitted")
	}
	if got := reviews.Load(); got != 0 {
		t.Fatalf("TokenReview calls = %d, want zero", got)
	}
}

func TestAdminListenerServesGRPCAndShutsDownWithAnOpenWatch(t *testing.T) {
	ca := peertesting.NewCA(t)
	address, shutdown := serveAdminTLS(t, ca, peertls.AppURI, testWorkloads(t).resolver, policy.NewIndex())

	connection := ca.Connect(t, address, peertls.AppURI, peertls.EgressProxyURI)
	requireAdminOnly(t, connection)
	// A workload bearer neither reads rules, which authenticate SVIDs alone, nor administers.
	workloadToken, err := api.WorkloadToken(t.Context(), auth.Account{Namespace: "test-ns", Name: "test-sandbox"}, testAudience)
	if err != nil {
		t.Fatal(err)
	}
	workload := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+workloadToken)
	if _, err := egressrulespb.NewEgressRulesClient(connection).GetRules(workload, &egressrulespb.GetRulesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("workload bearer rules access: %v, want Unauthenticated", err)
	}
	if _, err := egressadminpb.NewEgressAdminClient(connection).GetHealth(workload, &egressadminpb.GetHealthRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("workload admin access: %v, want Unauthenticated", err)
	}
	stream, err := egressadminpb.NewEgressAdminClient(connection).WatchDecisions(
		t.Context(),
		&egressadminpb.WatchDecisionsRequest{Filter: &egressadminpb.DecisionFilter{
			Scope: &egressadminpb.DecisionFilter_Unauthenticated{Unauthenticated: &egressadminpb.Unauthenticated{}},
		}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if first, err := stream.Recv(); err != nil || first.GetSnapshot() == nil {
		t.Fatalf("initial watch snapshot: %v, %v", first, err)
	}

	shutdown()
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatalf("the watch ended with %v, want a clean end", err)
	}
}

func TestAdminListenerServesRulesAndBackendAdministrationOverTLS(t *testing.T) {
	ca := peertesting.NewCA(t)
	workloads := testWorkloads(t)
	address, shutdown := serveAdminTLS(t, ca, peertls.AppURI, workloads.resolver, identityRulesIndex(workloads.agent))

	backend := ca.Connect(t, address, peertls.AppURI, peertls.EgressProxyURI)
	requireAdminOnly(t, backend)

	for _, tc := range []struct{ name, uri string }{
		{"pod-bound runner", workloads.runnerURI},
		{"standing credential", workloads.agentURI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := ca.Connect(t, address, tc.uri, peertls.EgressProxyURI)
			response, err := egressrulespb.NewEgressRulesClient(conn).GetRules(t.Context(), &egressrulespb.GetRulesRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if got := response.GetIdentity(); got.GetName() != workloads.agent.Name || got.GetUid() != workloads.agent.UID || response.GetSubject() != nil {
				t.Fatalf("rules caller: %v, want Identity %v", response, workloads.agent)
			}
			policies := response.GetPolicies()
			if len(policies) != 1 || policies[0].GetName() != rulesPolicyName || len(policies[0].GetRules()) != 1 ||
				!slices.Equal(policies[0].GetRules()[0].GetHosts(), []string{rulesHost}) {
				t.Fatalf("rules from Identity binding: %v", policies)
			}

			adminClient := egressadminpb.NewEgressAdminClient(conn)
			if _, err := adminClient.GetHealth(t.Context(), &egressadminpb.GetHealthRequest{}); status.Code(err) != codes.Unauthenticated {
				t.Fatalf("workload SVID admin access: %v, want Unauthenticated", err)
			}
			withToken := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+testToken)
			if _, err := adminClient.GetHealth(withToken, &egressadminpb.GetHealthRequest{}); status.Code(err) != codes.Unauthenticated {
				t.Fatalf("SVID plus admin bearer: %v, want Unauthenticated", err)
			}
		})
	}
	plain, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	plainContext, plainCancel := context.WithTimeout(t.Context(), time.Second)
	defer plainCancel()
	if _, err := healthpb.NewHealthClient(plain).Check(plainContext, &healthpb.HealthCheckRequest{}); err == nil {
		t.Fatal("TLS RPC listener accepted plaintext")
	}
	shutdown()
}

const (
	runnerCredentialID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	agentCredentialID  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	testPolicyNS       = "test-policy"
	rulesPolicyName    = "test-agent-egress"
	rulesHost          = "api.test.invalid"
)

// identityRulesIndex grants testAgent one policy and the runner's ServiceAccount none.
func identityRulesIndex(testAgent auth.Identity) *policy.Index {
	index := policy.NewIndex()
	index.Rules.PutIdentity(testAgent)
	index.Rules.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Namespace: testPolicyNS, Name: rulesPolicyName},
		Spec: policyapi.PolicySetSpec{Rules: []policyapi.Rule{
			{Type: resources.EgressRuleType, Hosts: []string{rulesHost}},
		}},
	})
	index.Rules.PutBinding(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: testPolicyNS, Name: testAgent.Name},
		Spec: policyapi.PolicyBindingSpec{
			Subject:    policyapi.Subject{Identity: &policyapi.IdentityRef{Name: testAgent.Name}},
			PolicySets: []string{rulesPolicyName},
		},
	})
	return index
}

type rulesWorkloads struct {
	resolver            *resolver.Resolver
	agent               auth.Identity
	runnerURI, agentURI string
}

// testWorkloads registers both a Pod-bound runner and a standing credential for the same Identity.
func testWorkloads(t *testing.T) rulesWorkloads {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, policyapi.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	uri, err := workloadid.ID{Namespace: "test-ns", Name: "test-sandbox", CredentialID: runnerCredentialID}.URI()
	if err != nil {
		t.Fatal(err)
	}
	objects := clientfake.NewClientBuilder().WithScheme(scheme).Build()
	policies := policyservice.New(t, objects, testPolicyNS, peertls.SessionsURI)
	testAgent := policies.CreateIdentityAndWait(t, "test-agent")
	pod := &workloadapi.Binding{PodUID: "00000000-0000-4000-8000-000000000001"}
	record := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: "test-sandbox", Labels: map[string]string{
			reference.SandboxLabel: "test-sandbox", reference.SandboxUIDLabel: "00000000-0000-4000-8000-000000000002",
		}},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: testAgent.Name, UID: types.UID(testAgent.UID)}}, Binding: pod,
			Pod: &workloadapi.PodRef{Name: "runner", UID: pod.PodUID},
		},
		Status: workloadapi.WorkloadCredentialStatus{CredentialID: runnerCredentialID, URI: uri, AcceptedBinding: pod},
	}
	account := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: "test-sandbox", UID: types.UID("test-account-uid")}}
	if err := objects.Create(t.Context(), account); err != nil {
		t.Fatal(err)
	}
	policies.RegisterWorkload(t, record)
	agentURI := policies.RegisterStandingWorkload(t, testAgent, workloadid.ID{
		Namespace: "test-ns", Name: testAgent.Name, CredentialID: agentCredentialID,
	})
	return rulesWorkloads{
		resolver:  policies.WorkloadResolver(t, []string{"test-ns"}, policies.View()),
		agent:     testAgent,
		runnerURI: uri,
		agentURI:  agentURI,
	}
}

// Kubernetes' native grpc probes send no bearer, so health is served whether or not the EgressAdmin
// API is configured.
func TestAdminListenerServesHealthWithoutTheAdminGRPCAPI(t *testing.T) {
	authentication, index := testRulesAuth(t)
	server, err := newAdminServer(config{}, admin.ServiceOptions{Index: readyIndex{}, HistoryHealth: idleHistory{}}, authentication, index)
	if err != nil {
		t.Fatal(err)
	}
	address, _ := serveAdmin(t, server)

	connection, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	requireServing(t, connection)
	_, err = egressadminpb.NewEgressAdminClient(connection).GetHealth(t.Context(), &egressadminpb.GetHealthRequest{})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("GetHealth without the admin gRPC API configured: %v, want Unimplemented", err)
	}
}
