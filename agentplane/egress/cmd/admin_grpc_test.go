package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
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
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	environmentruntimetransporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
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

type unavailableHistory struct{}

func (unavailableHistory) Health() history.Health { return history.Health{} }

// testRulesAuth authenticates Rules callers by SVID; a plaintext admin listener carries none.
func testRulesAuth(t *testing.T) (*identity.Authenticator, *policy.Index) {
	t.Helper()
	ca := environmentruntimetransporttesting.NewCA(t)
	return testRulesAuthWithCA(t, ca)
}

func testRulesAuthWithCA(t *testing.T, ca *environmentruntimetransporttesting.CA) (*identity.Authenticator, *policy.Index) {
	t.Helper()
	proxySVID := ca.Issue(t, peertls.EgressProxyURI)
	forward := listener.Config{
		ListenAddress: "127.0.0.1:0",
		TLS:           &listener.TLS{CertFile: proxySVID.CertFile, KeyFile: proxySVID.KeyFile},
		Auth:          []*listener.SPIFFEAuth{{CAFile: ca.RootFile}},
	}
	records, _ := testResolver(t)
	authentication, err := identity.NewAuthenticator(forward, records)
	if err != nil {
		t.Fatal(err)
	}
	return authentication, policy.NewIndex()
}

func TestAdminServicePeerTLSIsMethodScopedAndRejectsBearerAccess(t *testing.T) {
	ca := environmentruntimetransporttesting.NewCA(t)
	proxySVID := ca.Issue(t, peertls.EgressProxyURI)
	forward := listener.Config{
		ListenAddress: "127.0.0.1:0",
		TLS:           &listener.TLS{CertFile: proxySVID.CertFile, KeyFile: proxySVID.KeyFile},
		Auth:          []*listener.SPIFFEAuth{{CAFile: ca.RootFile}},
	}
	valid, err := api.TokenReviews().Create(t.Context(), &authenticationv1.TokenReview{
		Spec: authenticationv1.TokenReviewSpec{Token: testToken, Audiences: []string{testAudience}},
	}, metav1.CreateOptions{})
	if err != nil || !valid.Status.Authenticated {
		t.Fatalf("legacy bearer is not valid: review=%v, err=%v", valid, err)
	}
	// Count all Kubernetes transport requests used by the receiver's live workload resolver.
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
	records, err := resolver.NewKubernetes(kubeConfig, []string{"test-ns"}, policyservice.New(t, identityObjects, testPolicyNS, peertls.SessionsURI).View())
	if err != nil {
		t.Fatal(err)
	}
	authentication, err := identity.NewAuthenticator(forward, records)
	if err != nil {
		t.Fatal(err)
	}
	index := policy.NewIndex()
	server, err := newAdminServer(config{
		AdminGRPCServiceCallers: []string{peertls.ActionsURI},
		Forward:                 forward,
	}, admin.ServiceOptions{
		Decisions: noDecisions{}, Changes: quietChanges{}, HistoryHealth: idleHistory{}, Index: readyIndex{},
	}, authentication, index)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Shutdown(context.Background()) })

	dial := func(t *testing.T, tlsConfig *tls.Config) *grpc.ClientConn {
		t.Helper()
		connection, err := grpc.NewClient(listener.Addr().String(), grpc.WithNoProxy(), grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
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
	if _, err := egressadminpb.NewEgressAdminClient(allowed).GetHealth(context.Background(), &egressadminpb.GetHealthRequest{}); err != nil {
		t.Fatalf("allowlisted service caller: %v", err)
	}
	if _, err := egressrulespb.NewEgressRulesClient(allowed).GetRules(context.Background(), &egressrulespb.GetRulesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("EgressRules admitted an EgressAdmin service caller: %v", err)
	}
	if _, err := egressadminpb.NewEgressAdminClient(allowed).GetHealth(
		metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+testToken),
		&egressadminpb.GetHealthRequest{},
	); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("service certificate was combined with a bearer: %v", err)
	}

	unlisted := dial(t, serviceTLS(peertls.NotificationsURI))
	if _, err := egressadminpb.NewEgressAdminClient(unlisted).GetHealth(context.Background(), &egressadminpb.GetHealthRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unlisted service peer called EgressAdmin: %v", err)
	}

	bearerTLS, err := (peertls.ClientTLS{CAFile: ca.RootFile, ServerURI: peertls.EgressProxyURI}).TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	bearer := dial(t, bearerTLS)
	if _, err := healthpb.NewHealthClient(bearer).Check(context.Background(), &healthpb.HealthCheckRequest{}); err != nil {
		t.Fatalf("certificate-free TLS probe: %v", err)
	}
	for _, method := range grpcmethods.Of(egressadminpb.EgressAdmin_ServiceDesc) {
		if err := method.Call(metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+testToken), bearer); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("%s accepted a valid legacy bearer without a certificate: %v", method.Name, err)
		}
	}

	untrustedCA := environmentruntimetransporttesting.NewCA(t)
	untrustedSVID := untrustedCA.Issue(t, peertls.ActionsURI)
	untrustedLeaf, err := tls.LoadX509KeyPair(untrustedSVID.CertFile, untrustedSVID.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	// Reuse the legitimate server's verifier and force the invalid client leaf to be offered.
	untrustedTLS := bearerTLS.Clone()
	untrustedTLS.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		return &untrustedLeaf, nil
	}
	untrusted := dial(t, untrustedTLS)
	if _, err := egressadminpb.NewEgressAdminClient(untrusted).GetHealth(metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+testToken), &egressadminpb.GetHealthRequest{}); err == nil {
		t.Fatal("service certificate from an untrusted CA was admitted")
	}
	if got := reviews.Load(); got != 0 {
		t.Fatalf("TokenReview calls = %d, want zero", got)
	}
}

func TestAdminListenerServesGRPCAndShutsDownWithAnOpenWatch(t *testing.T) {
	ca := environmentruntimetransporttesting.NewCA(t)
	proxySVID := ca.Issue(t, peertls.EgressProxyURI)
	c := config{
		AdminGRPCServiceCallers: []string{peertls.AppURI},
		Forward: listener.Config{
			ListenAddress: "127.0.0.1:0",
			TLS:           &listener.TLS{CertFile: proxySVID.CertFile, KeyFile: proxySVID.KeyFile},
			Auth:          []*listener.SPIFFEAuth{{CAFile: ca.RootFile}},
		},
	}
	authentication, index := testRulesAuthWithCA(t, ca)
	server, err := newAdminServer(c, admin.ServiceOptions{
		Decisions: noDecisions{}, Changes: quietChanges{}, HistoryHealth: idleHistory{}, Index: readyIndex{},
	}, authentication, index)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- serving("admin", server.Serve(listener)) }()

	clientCredentials, err := ca.Issue(t, peertls.AppURI).ClientCredentials(peertls.EgressProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(clientCredentials))
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	probe, err := healthpb.NewHealthClient(connection).Check(context.Background(), &healthpb.HealthCheckRequest{})
	if err != nil || probe.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("health probe: %v, %v", probe, err)
	}
	admitted := context.Background()
	health, err := egressadminpb.NewEgressAdminClient(connection).GetHealth(admitted, &egressadminpb.GetHealthRequest{})
	if err != nil || !health.GetReady() {
		t.Fatalf("GetHealth: %v, %v", health, err)
	}
	// A workload bearer neither reads rules, which authenticate SVIDs alone, nor administers.
	workloadToken, err := api.WorkloadToken(context.Background(), auth.Account{Namespace: "test-ns", Name: "test-sandbox"}, testAudience)
	if err != nil {
		t.Fatal(err)
	}
	workload := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+workloadToken)
	if _, err := egressrulespb.NewEgressRulesClient(connection).GetRules(workload, &egressrulespb.GetRulesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("workload bearer rules access: %v, want Unauthenticated", err)
	}
	if _, err := egressadminpb.NewEgressAdminClient(connection).GetHealth(workload, &egressadminpb.GetHealthRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("workload admin access: %v, want Unauthenticated", err)
	}
	if _, err := egressrulespb.NewEgressRulesClient(connection).GetRules(context.Background(), &egressrulespb.GetRulesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("service peer rules access: %v, want PermissionDenied", err)
	}
	stream, err := egressadminpb.NewEgressAdminClient(connection).WatchDecisions(
		admitted,
		&egressadminpb.WatchDecisionsRequest{Filter: &egressadminpb.DecisionFilter{
			Scope: &egressadminpb.DecisionFilter_Unauthenticated{Unauthenticated: &egressadminpb.Unauthenticated{}},
		}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown with a watch open: %v", err)
	}
	if err := <-served; err != nil {
		t.Fatalf("a server shut down on purpose reported %v", err)
	}
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatalf("the watch ended with %v, want a clean end", err)
	}
}

func TestAdminListenerServesRulesAndBackendAdministrationOverTLS(t *testing.T) {
	ca := environmentruntimetransporttesting.NewCA(t)
	proxySVID := ca.Issue(t, peertls.EgressProxyURI)
	forward := listener.Config{
		ListenAddress: "127.0.0.1:0",
		TLS:           &listener.TLS{CertFile: proxySVID.CertFile, KeyFile: proxySVID.KeyFile},
		Auth:          []*listener.SPIFFEAuth{{CAFile: ca.RootFile}},
	}
	records, testAgent := testResolver(t)
	workloadAuth, err := identity.NewAuthenticator(forward, records)
	if err != nil {
		t.Fatal(err)
	}
	server, err := newAdminServer(config{
		Forward: forward, AdminGRPCServiceCallers: []string{peertls.AppURI},
	}, admin.ServiceOptions{
		Decisions: noDecisions{}, Changes: quietChanges{}, HistoryHealth: idleHistory{}, Index: readyIndex{},
	}, workloadAuth, identityRulesIndex(testAgent))
	if err != nil {
		t.Fatal(err)
	}
	adminListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- serving("admin", server.Serve(adminListener)) }()
	stopped := false
	t.Cleanup(func() {
		if stopped {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	})

	backendCredentials, err := ca.Issue(t, peertls.AppURI).ClientCredentials(peertls.EgressProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	backend, err := grpc.NewClient(adminListener.Addr().String(), grpc.WithTransportCredentials(backendCredentials))
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	probe, err := healthpb.NewHealthClient(backend).Check(context.Background(), &healthpb.HealthCheckRequest{})
	if err != nil || probe.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("TLS health probe: %v, %v", probe, err)
	}
	adminContext := context.Background()
	adminHealth, err := egressadminpb.NewEgressAdminClient(backend).GetHealth(adminContext, &egressadminpb.GetHealthRequest{})
	if err != nil || !adminHealth.GetReady() {
		t.Fatalf("TLS admin API: %v, %v", adminHealth, err)
	}
	if _, err := egressrulespb.NewEgressRulesClient(backend).GetRules(adminContext, &egressrulespb.GetRulesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Rules with a service certificate: %v, want PermissionDenied", err)
	}

	runnerURI, err := workloadid.ID{Namespace: "test-ns", Name: "test-sandbox", CredentialID: runnerCredentialID}.URI()
	if err != nil {
		t.Fatal(err)
	}
	runnerSVID := ca.Issue(t, runnerURI)
	runnerCredentials, err := runnerSVID.ClientCredentials(peertls.EgressProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	secured, err := grpc.NewClient(adminListener.Addr().String(), grpc.WithTransportCredentials(runnerCredentials))
	if err != nil {
		t.Fatal(err)
	}
	defer secured.Close()
	response, err := egressrulespb.NewEgressRulesClient(secured).GetRules(context.Background(), &egressrulespb.GetRulesRequest{})
	if err != nil || response.GetIdentity().GetName() != testAgent.Name || response.GetSubject() != nil ||
		len(response.GetPolicies()) != 1 || response.GetPolicies()[0].GetName() != "test-agent-egress" {
		t.Fatalf("SVID Rules response: %v, %v", response, err)
	}
	// An Identity caller is answered with the rules of the bindings naming that Identity.
	agentURI, err := workloadid.ID{Namespace: "test-ns", Name: "test-agent", CredentialID: agentCredentialID}.URI()
	if err != nil {
		t.Fatal(err)
	}
	agentCredentials, err := ca.Issue(t, agentURI).ClientCredentials(peertls.EgressProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := grpc.NewClient(adminListener.Addr().String(), grpc.WithTransportCredentials(agentCredentials))
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	response, err = egressrulespb.NewEgressRulesClient(agent).GetRules(context.Background(), &egressrulespb.GetRulesRequest{})
	if err != nil || response.GetIdentity().GetName() != "test-agent" || response.GetSubject() != nil ||
		len(response.GetPolicies()) != 1 || response.GetPolicies()[0].GetName() != "test-agent-egress" {
		t.Fatalf("Identity Rules response: %v, %v", response, err)
	}

	if _, err := egressadminpb.NewEgressAdminClient(secured).GetHealth(context.Background(), &egressadminpb.GetHealthRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("workload SVID admin access: %v, want Unauthenticated", err)
	}
	if _, err := egressadminpb.NewEgressAdminClient(secured).GetHealth(metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+testToken), &egressadminpb.GetHealthRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("SVID plus admin bearer: %v, want Unauthenticated", err)
	}
	plain, err := grpc.NewClient(adminListener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	plainContext, plainCancel := context.WithTimeout(t.Context(), time.Second)
	defer plainCancel()
	if _, err := healthpb.NewHealthClient(plain).Check(plainContext, &healthpb.HealthCheckRequest{}); err == nil {
		t.Fatal("TLS RPC listener accepted plaintext")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	stopped = true
	if err := <-served; err != nil {
		t.Fatalf("server shut down on purpose reported %v", err)
	}
}

const (
	runnerCredentialID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	agentCredentialID  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	testPolicyNS       = "test-policy"
)

// identityRulesIndex grants testAgent one policy and the runner's ServiceAccount none.
func identityRulesIndex(testAgent auth.Identity) *policy.Index {
	index := policy.NewIndex()
	index.Rules.PutIdentity(testAgent)
	index.Rules.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Namespace: testPolicyNS, Name: "test-agent-egress"},
		Spec: policyapi.PolicySetSpec{Rules: []policyapi.Rule{
			{Type: resources.EgressRuleType, Hosts: []string{"api.test.invalid"}},
		}},
	})
	index.Rules.PutBinding(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: testPolicyNS, Name: "test-agent"},
		Spec: policyapi.PolicyBindingSpec{
			Subject:    policyapi.Subject{Identity: &policyapi.IdentityRef{Name: testAgent.Name}},
			PolicySets: []string{"test-agent-egress"},
		},
	})
	return index
}

// testResolver holds the record the Sandbox Controller and the issuer would write for an accepted
// runner Pod, and its subject, and returns the Identity test-agent that PolicyService created and the standing
// credential names.
func testResolver(t *testing.T) (*resolver.Resolver, auth.Identity) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, workloadapi.AddToScheme, policyapi.AddToScheme} {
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
	created := policies.CreateIdentityAndWait(t, "test-agent")
	testAgent := created
	pod := &workloadapi.Binding{PodUID: "00000000-0000-4000-8000-000000000001"}
	record := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: "test-sandbox", OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "agentplane.allegedly.works/v1alpha1", Kind: "Sandbox", Name: "test-sandbox", UID: "00000000-0000-4000-8000-000000000002", Controller: new(true),
		}}},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: testAgent.Name, UID: types.UID(testAgent.UID)}}, Binding: pod,
			Pod: &workloadapi.PodRef{Name: "runner", UID: pod.PodUID},
		},
		Status: workloadapi.WorkloadCredentialStatus{CredentialID: runnerCredentialID, URI: uri, AcceptedBinding: pod},
	}
	account := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: "test-sandbox", UID: types.UID("test-account-uid")}}
	agentURI, err := workloadid.ID{Namespace: "test-ns", Name: "test-agent", CredentialID: agentCredentialID}.URI()
	if err != nil {
		t.Fatal(err)
	}
	standing := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: "test-ns", Name: "test-agent"},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: testAgent.Name, UID: types.UID(testAgent.UID)}},
		},
		Status: workloadapi.WorkloadCredentialStatus{CredentialID: agentCredentialID, URI: agentURI},
	}
	for _, object := range []client.Object{record, account, standing} {
		if err := objects.Create(t.Context(), object); err != nil {
			t.Fatal(err)
		}
	}
	records, err := resolver.New(objects, []string{"test-ns"}, policies.View())
	if err != nil {
		t.Fatal(err)
	}
	return records, testAgent
}

// Kubernetes' native grpc probes send no bearer, so health is served whether or not the EgressAdmin
// API is configured.
func TestAdminListenerServesHealthWithoutTheAdminGRPCAPI(t *testing.T) {
	authentication, index := testRulesAuth(t)
	server, err := newAdminServer(config{}, admin.ServiceOptions{Index: readyIndex{}, HistoryHealth: idleHistory{}}, authentication, index)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Shutdown(context.Background()) }()

	connection, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	probe, err := healthpb.NewHealthClient(connection).Check(context.Background(), &healthpb.HealthCheckRequest{})
	if err != nil || probe.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("health probe: %v, %v", probe, err)
	}
	_, err = egressadminpb.NewEgressAdminClient(connection).GetHealth(context.Background(), &egressadminpb.GetHealthRequest{})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("GetHealth without the admin gRPC API configured: %v, want Unimplemented", err)
	}
}

func TestInferenceReadinessRemainsHealthyDuringEgressHistoryOutage(t *testing.T) {
	authentication, index := testRulesAuth(t)
	inferenceReady := true
	server, err := newAdminServer(
		config{},
		admin.ServiceOptions{Index: readyIndex{}, HistoryHealth: unavailableHistory{}},
		authentication,
		index,
		func() bool { return inferenceReady },
	)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Shutdown(context.Background()) }()

	connection, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	check := func(service string, want healthpb.HealthCheckResponse_ServingStatus) {
		t.Helper()
		response, err := healthpb.NewHealthClient(connection).Check(
			context.Background(), &healthpb.HealthCheckRequest{Service: service},
		)
		if err != nil || response.GetStatus() != want {
			t.Fatalf("health service %q = %v, %v; want %v", service, response.GetStatus(), err, want)
		}
	}
	check("", healthpb.HealthCheckResponse_NOT_SERVING)
	check(admin.InferenceReadinessService, healthpb.HealthCheckResponse_SERVING)

	inferenceReady = false
	check(admin.InferenceReadinessService, healthpb.HealthCheckResponse_NOT_SERVING)
}
