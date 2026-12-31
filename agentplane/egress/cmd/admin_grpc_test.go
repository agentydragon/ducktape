package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	egressadminpb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_adminpb"
	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/egress/egressconfig"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/admin"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/history"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policytest"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	authenticationv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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

func testForward(t *testing.T, ca *peertesting.CA) *listenerconfig.Listener {
	t.Helper()
	proxySVID := ca.Issue(t, peertls.EgressProxyURI)
	return &listenerconfig.Listener{
		ListenAddress: proto.String("127.0.0.1:0"),
		Tls:           &listenerconfig.TLS{CertFile: proto.String(proxySVID.CertFile), KeyFile: proto.String(proxySVID.KeyFile)},
		Spiffe:        &listenerconfig.SpiffeAuth{CaFile: proto.String(ca.RootFile)},
	}
}

func rulesAuthenticator(t *testing.T, records resolver.PeerResolver) *identity.Authenticator {
	t.Helper()
	authentication, err := identity.NewAuthenticator(records)
	if err != nil {
		t.Fatal(err)
	}
	return authentication
}

func serveAdminTLS(t *testing.T, ca *peertesting.CA, caller string, records resolver.PeerResolver, index *policy.Index) (string, func()) {
	t.Helper()
	server, err := newAdminServer(config{settings: &egressconfig.Settings{
		Forward: testForward(t, ca), AdminGrpcServiceCallers: []string{caller},
	}}, admin.ServiceOptions{
		Decisions: noDecisions{}, WindowSubscriberQueue: 16, Changes: quietChanges{}, HistoryHealth: idleHistory{}, Index: readyIndex{},
	}, rulesAuthenticator(t, records), index, nil)
	if err != nil {
		t.Fatal(err)
	}
	return serveAdmin(t, server)
}

// serveAdmin exercises the production drain path, including when a test
// stops the server with a watch still open. Cleanup also runs on early failure.
func serveAdmin(t *testing.T, server *adminServer) (address string, shutdown func()) {
	t.Helper()
	bound := listenertest.Loopback(t)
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
	health, err := egressadminpb.NewEgressAdminServiceClient(conn).GetHealth(t.Context(), &egressadminpb.GetHealthRequest{})
	if err != nil || !health.GetReady() {
		t.Fatalf("admin health: %v, %v", health, err)
	}
	if _, err := egressrulespb.NewEgressRulesServiceClient(conn).GetRules(t.Context(), &egressrulespb.GetRulesRequest{}); status.Code(err) != codes.PermissionDenied {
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
	policies := policyservice.New(t, testPolicyNS, peertls.SessionsURI)
	records := policies.WorkloadResolver(t, []string{"test-ns"}, policies.View())
	address, _ := serveAdminTLS(t, ca, peertls.ActionsURI, records, policy.NewIndex())

	dial := func(t *testing.T, tlsConfig *tls.Config) *grpc.ClientConn {
		t.Helper()
		return grpcserver.NewClient(t, address, grpc.WithNoProxy(), grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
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
	if _, err := egressadminpb.NewEgressAdminServiceClient(allowed).GetHealth(
		metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+testToken),
		&egressadminpb.GetHealthRequest{},
	); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("service certificate was combined with a bearer: %v", err)
	}

	unlisted := dial(t, serviceTLS(peertls.GitHubObserverURI))
	if _, err := egressadminpb.NewEgressAdminServiceClient(unlisted).GetHealth(t.Context(), &egressadminpb.GetHealthRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unlisted service peer called EgressAdmin: %v", err)
	}

	bearerTLS, err := (peertls.ClientTLS{CAFile: ca.RootFile, ServerURI: peertls.EgressProxyURI}).TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	bearer := dial(t, bearerTLS)
	requireServing(t, bearer)
	for _, method := range grpcmethods.Of(egressadminpb.EgressAdminService_ServiceDesc) {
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
	if _, err := egressadminpb.NewEgressAdminServiceClient(mixed).GetHealth(withToken, &egressadminpb.GetHealthRequest{}); err == nil {
		t.Fatal("service certificate from an untrusted CA was admitted")
	}
}

func TestAdminListenerServesGRPCAndShutsDownWithAnOpenWatch(t *testing.T) {
	ca := peertesting.NewCA(t)
	address, shutdown := serveAdminTLS(t, ca, peertls.AppURI, testWorkloads(t).resolver, policy.NewIndex())

	connection := ca.Connect(t, address, peertls.AppURI, peertls.EgressProxyURI)
	requireAdminOnly(t, connection)
	// A workload bearer neither reads rules, which authenticate SVIDs alone, nor administers.
	workloadToken, err := api.WorkloadToken(t.Context(), auth.Account{Namespace: "test-ns", Name: "test-environment"}, testAudience)
	if err != nil {
		t.Fatal(err)
	}
	workload := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+workloadToken)
	if _, err := egressrulespb.NewEgressRulesServiceClient(connection).GetRules(workload, &egressrulespb.GetRulesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("workload bearer rules access: %v, want Unauthenticated", err)
	}
	if _, err := egressadminpb.NewEgressAdminServiceClient(connection).GetHealth(workload, &egressadminpb.GetHealthRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("workload admin access: %v, want Unauthenticated", err)
	}
	stream, err := egressadminpb.NewEgressAdminServiceClient(connection).WatchDecisions(
		t.Context(),
		&egressadminpb.WatchDecisionsRequest{Filter: &egressadminpb.DecisionFilter{
			Scope: &egressadminpb.DecisionFilter_Unauthenticated{Unauthenticated: &egressadminpb.Unauthenticated{}},
		}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if first, err := stream.Recv(); err != nil || first.GetCaughtUp() == nil {
		t.Fatalf("opening of an empty window: %v, %v", first, err)
	}

	shutdown()
	if frame, err := stream.Recv(); err != nil || frame.GetReconnectRequired() == nil {
		t.Fatalf("frame on shutdown: %v, %v; want reconnect_required", frame, err)
	}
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
			response, err := egressrulespb.NewEgressRulesServiceClient(conn).GetRules(t.Context(), &egressrulespb.GetRulesRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if got := response.GetIdentity(); got.GetName() != workloads.agent.Name || got.GetUid() != workloads.agent.UID {
				t.Fatalf("rules caller: %v, want Identity %v", response, workloads.agent)
			}
			policies := response.GetPolicies()
			if len(policies) != 1 || policies[0].GetName() != rulesPolicyName || len(policies[0].GetRules()) != 1 ||
				!slices.Equal(policies[0].GetRules()[0].GetHosts(), []string{rulesHost}) {
				t.Fatalf("rules from Identity binding: %v", policies)
			}

			// The workload reads health and its own Identity's decisions; the streams stay with services.
			adminClient := egressadminpb.NewEgressAdminServiceClient(conn)
			if _, err := adminClient.GetHealth(t.Context(), &egressadminpb.GetHealthRequest{}); err != nil {
				t.Fatalf("workload SVID GetHealth: %v", err)
			}
			own := &egressadminpb.DecisionFilter{Scope: &egressadminpb.DecisionFilter_IdentityUid{IdentityUid: workloads.agent.UID}}
			if _, err := adminClient.ListDecisions(t.Context(), &egressadminpb.ListDecisionsRequest{Filter: own}); err != nil {
				t.Fatalf("workload SVID ListDecisions of its own Identity: %v", err)
			}
			other := &egressadminpb.DecisionFilter{Scope: &egressadminpb.DecisionFilter_IdentityUid{IdentityUid: "test-other-identity-uid"}}
			if _, err := adminClient.ListDecisions(t.Context(), &egressadminpb.ListDecisionsRequest{Filter: other}); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("workload SVID ListDecisions of another Identity: %v, want PermissionDenied", err)
			}
			watch, err := adminClient.WatchDecisions(t.Context(), &egressadminpb.WatchDecisionsRequest{Filter: own})
			if err == nil {
				_, err = watch.Recv()
			}
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("workload SVID WatchDecisions: %v, want Unauthenticated", err)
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
	index.Rules.PutIdentity(testAgent.UID)
	index.Rules.PutPolicySet(policytest.Set(testPolicyNS, rulesPolicyName, &resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{rulesHost}}}}))
	index.Rules.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Namespace: testPolicyNS, Name: testAgent.Name},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: testAgent.UID}}},
			PolicySetRefs: policytest.SetRefs(rulesPolicyName),
		},
	})
	return index
}

type rulesWorkloads struct {
	resolver            *resolver.Resolver
	identities          *identitycache.Cache
	agent               auth.Identity
	runnerURI, agentURI string
}

// testWorkloads registers both a Pod-bound runner and a standing credential for the same Identity.
func testWorkloads(t *testing.T) rulesWorkloads {
	t.Helper()
	uri, err := workloadid.ID{Namespace: "test-ns", Name: "test-environment", CredentialID: runnerCredentialID}.URI()
	if err != nil {
		t.Fatal(err)
	}
	policies := policyservice.New(t, testPolicyNS, peertls.SessionsURI)
	testAgent := policies.CreateIdentityAndWait(t, "test-agent")
	pod := registration.Pod{Name: "runner", UID: "00000000-0000-4000-8000-000000000001"}
	record := &registration.Registration{
		Namespace: "test-ns", Name: "test-environment", Holder: registration.Environment{Name: "test-environment", UID: "00000000-0000-4000-8000-000000000002"},
		Subject: registration.Identity{Name: testAgent.Name, UID: types.UID(testAgent.UID)}, Binding: pod,
		Status: registration.Status{CredentialID: runnerCredentialID, Accepted: pod.Incarnation()},
	}
	policies.RegisterWorkload(t, record)
	agentURI := policies.RegisterStandingWorkload(t, testAgent, workloadid.ID{
		Namespace: "test-ns", Name: testAgent.Name, CredentialID: agentCredentialID,
	})
	return rulesWorkloads{
		resolver:   policies.WorkloadResolver(t, []string{"test-ns"}, policies.View()),
		identities: policies.View(),
		agent:      testAgent,
		runnerURI:  uri,
		agentURI:   agentURI,
	}
}

// Only direct hosts may run annotated calls as an Identity. Actions can discover both APIs.
func TestDirectToolIdentityScopesEgressAccess(t *testing.T) {
	ca := peertesting.NewCA(t)
	workloads := testWorkloads(t)
	server, err := newAdminServer(config{settings: &egressconfig.Settings{
		Forward: testForward(t, ca), AdminGrpcServiceCallers: []string{peertls.AppURI},
		ServiceDelegation: &delegationconfig.ServiceDelegation{
			DirectTools: proto.Bool(true),
		},
	}}, admin.ServiceOptions{
		Decisions: noDecisions{}, WindowSubscriberQueue: 16, Changes: quietChanges{}, HistoryHealth: idleHistory{}, Index: readyIndex{},
	}, rulesAuthenticator(t, workloads.resolver), identityRulesIndex(workloads.agent), workloads.identities)
	if err != nil {
		t.Fatal(err)
	}
	address, _ := serveAdmin(t, server)
	actions := ca.Connect(t, address, peertls.ActionsURI, peertls.EgressProxyURI)
	legacy := grpcmethods.WithActionDelegation(t, t.Context(), workloads.agent)
	if _, err := egressrulespb.NewEgressRulesServiceClient(actions).GetRules(legacy, &egressrulespb.GetRulesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("retired caller delegation: %v", err)
	}
	sampler := ca.Connect(t, address, peertls.CentralSamplerURI, peertls.EgressProxyURI)
	raw, err := auth.MarshalDelegation(&delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: workloads.agent.Name, Uid: workloads.agent.UID}},
		Provenance:      &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: uuid.NewString()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	asAgent := metadata.AppendToOutgoingContext(t.Context(), auth.DelegationMetadataKey, string(raw))

	rules, err := egressrulespb.NewEgressRulesServiceClient(sampler).GetRules(asAgent, &egressrulespb.GetRulesRequest{})
	if err != nil || rules.GetIdentity().GetUid() != workloads.agent.UID || len(rules.GetPolicies()) != 1 {
		t.Fatalf("delegated GetRules: %v, %v", rules, err)
	}
	adminClient := egressadminpb.NewEgressAdminServiceClient(sampler)
	own := &egressadminpb.DecisionFilter{Scope: &egressadminpb.DecisionFilter_IdentityUid{IdentityUid: workloads.agent.UID}}
	if _, err := adminClient.ListDecisions(asAgent, &egressadminpb.ListDecisionsRequest{Filter: own}); err != nil {
		t.Fatalf("delegated ListDecisions of its own Identity: %v", err)
	}
	for name, filter := range map[string]*egressadminpb.DecisionFilter{
		"another Identity": {Scope: &egressadminpb.DecisionFilter_IdentityUid{IdentityUid: "00000000-0000-4000-8000-0000000000ff"}},
		"a ServiceAccount": {Scope: &egressadminpb.DecisionFilter_Subject{Subject: &identitypb.ServiceAccount{Namespace: "test-ns", Name: "test-environment"}}},
		"unauthenticated":  {Scope: &egressadminpb.DecisionFilter_Unauthenticated{Unauthenticated: &egressadminpb.Unauthenticated{}}},
	} {
		if _, err := adminClient.ListDecisions(asAgent, &egressadminpb.ListDecisionsRequest{Filter: filter}); status.Code(err) != codes.PermissionDenied {
			t.Errorf("delegated ListDecisions of %s: %v, want PermissionDenied", name, err)
		}
	}
	if health, err := adminClient.GetHealth(asAgent, &egressadminpb.GetHealthRequest{}); err != nil || !health.GetReady() {
		t.Fatalf("delegated GetHealth: %v, %v", health, err)
	}
	actionMethods := auth.ActionMethods(&egressadminpb.EgressAdminService_ServiceDesc)
	for _, method := range grpcmethods.Of(egressadminpb.EgressAdminService_ServiceDesc) {
		if !slices.Contains(actionMethods, method.Name) {
			if err := method.Call(asAgent, sampler); status.Code(err) != codes.PermissionDenied {
				t.Errorf("delegated %s, which is not an Action: %v, want PermissionDenied", method.Name, err)
			}
		}
	}

	if _, err := egressadminpb.NewEgressAdminServiceClient(actions).GetHealth(t.Context(), &egressadminpb.GetHealthRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Action Service as itself, not an admin caller: %v, want PermissionDenied", err)
	}
	for _, service := range []protoreflect.FullName{"agentplane.egress.EgressRulesService", "agentplane.egress.EgressAdminService"} {
		if _, err := discovery.Service(t.Context(), actions, service); err != nil {
			t.Errorf("Action Service reflection of %s: %v", service, err)
		}
	}
}

// Kubernetes' native grpc probes send no bearer, so health is served whether or not the EgressAdmin
// API is configured.
func TestAdminListenerServesHealthWithoutTheAdminGRPCAPI(t *testing.T) {
	ca := peertesting.NewCA(t)
	server, err := newAdminServer(
		config{settings: &egressconfig.Settings{Forward: testForward(t, ca)}},
		admin.ServiceOptions{Index: readyIndex{}, HistoryHealth: idleHistory{}},
		rulesAuthenticator(t, testWorkloads(t).resolver), policy.NewIndex(), nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	address, _ := serveAdmin(t, server)

	probeTLS, err := (peertls.ClientTLS{CAFile: ca.RootFile, ServerURI: peertls.EgressProxyURI}).TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcserver.NewClient(t, address, grpc.WithNoProxy(), grpc.WithTransportCredentials(credentials.NewTLS(probeTLS)))
	requireServing(t, connection)
	_, err = egressadminpb.NewEgressAdminServiceClient(connection).GetHealth(t.Context(), &egressadminpb.GetHealthRequest{})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("GetHealth without the admin gRPC API configured: %v, want Unimplemented", err)
	}
}
