package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/api/modelconfigpb"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestWorkloadModelConfigGRPCUsesVerifiedTLSHTTPPeer(t *testing.T) {
	workload := workloadauthtesting.NewWorkload(t, api, policyservice.ForTest(t, testPolicyNamespace, peertls.SessionsURI), testNamespace, "llm-model-config-grpc")
	ca := transporttesting.NewCA(t)
	serverCredentials := ca.Issue(t, peertls.LLMIngressURI)
	clientCredentials := ca.IssueWithUsage(t, workload.URI, x509.ExtKeyUsageClientAuth)
	resolver := workload.SVIDResolver(t, []string{testNamespace}, policyservice.ForTest(t, testPolicyNamespace, peertls.SessionsURI).View())
	service := &countedModelConfigService{delegate: &modelConfigService{
		models: map[string]*llmingressconfig.Model{"configured": {Model: proto.String("configured"), TotalContextBudgetTokens: proto.Int32(8192)}},
	}}
	grpcServer := newModelConfigServer(auth.AnySubject(resolver), service)
	address := serveWorkloadModelConfigHTTP2(t, grpcServer, serverCredentials)
	client := newWorkloadModelConfigGRPCClient(t, address, clientCredentials, clientCredentials)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	response, err := modelconfigpb.NewModelConfigServiceClient(client).GetModelConfig(
		ctx,
		&modelconfigpb.GetModelConfigRequest{Model: "configured"},
	)
	if err != nil || response.GetTotalContextBudgetTokens() != 8192 {
		t.Fatalf("SVID-authenticated model config = %v, %v; want configured budget", response, err)
	}
	if got := service.calls.Load(); got != 1 {
		t.Fatalf("ModelConfig handler calls = %d, want one after actual TLS peer admission", got)
	}
}

func TestWorkloadModelConfigReadinessWaitsForIdentitySnapshot(t *testing.T) {
	policy := policyservice.ForTest(t, testPolicyNamespace, peertls.SessionsURI)
	workload := workloadauthtesting.NewWorkload(t, api, policy, testNamespace, "llm-model-config-delayed-snapshot")
	releaseSnapshot := make(chan struct{})
	watchStarted := make(chan struct{}, 1)
	delayedPolicy := &delayedIdentitySnapshotPolicy{
		PolicyServiceClient: policy.Policy(),
		release:             releaseSnapshot,
		started:             watchStarted,
	}
	identities, err := identitycache.New(delayedPolicy, identitycache.StandardGrace)
	if err != nil {
		t.Fatal(err)
	}
	cacheContext, cancelCache := context.WithCancel(t.Context())
	cacheDone := make(chan struct{})
	go func() {
		defer close(cacheDone)
		_ = identities.Run(cacheContext)
	}()
	t.Cleanup(func() {
		cancelCache()
		<-cacheDone
	})
	channeltest.ReceiveWithin(t, 5*time.Second, watchStarted, "Identity watch startup")

	resolver := policyservice.ForTest(t, testPolicyNamespace, peertls.SessionsURI).SVIDResolver(t, []string{testNamespace}, identities)
	service := &countedModelConfigService{delegate: &modelConfigService{
		models: map[string]*llmingressconfig.Model{"configured": {Model: proto.String("configured"), TotalContextBudgetTokens: proto.Int32(8192)}},
	}}
	grpcServer, healthStatus := newModelConfigServerWithHealth(auth.AnySubject(resolver), service)
	serviceServer := &EmbeddedService{healthStatus: healthStatus}
	if err := serviceServer.GateIdentityReadiness(t.Context(), identities.WaitCurrent); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(serviceServer.stopHealthGate)

	ca := transporttesting.NewCA(t)
	address := serveWorkloadModelConfigHTTP2(t, grpcServer, ca.Issue(t, peertls.LLMIngressURI))
	clientCredentials := ca.IssueWithUsage(t, workload.URI, x509.ExtKeyUsageClientAuth)
	client := newWorkloadModelConfigGRPCClient(t, address, clientCredentials, clientCredentials)
	healthClient := healthpb.NewHealthClient(client)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	checkHealth := func(service string) healthpb.HealthCheckResponse_ServingStatus {
		t.Helper()
		response, err := healthClient.Check(ctx, &healthpb.HealthCheckRequest{Service: service})
		if err != nil {
			t.Fatalf("health check for %q: %v", service, err)
		}
		return response.GetStatus()
	}
	if got := checkHealth(""); got != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Fatalf("readiness before Identity snapshot = %v, want NOT_SERVING", got)
	}
	assertTCPProbePasses(t, address)
	modelConfig := modelconfigpb.NewModelConfigServiceClient(client)
	request := &modelconfigpb.GetModelConfigRequest{Model: "configured"}
	if _, err := modelConfig.GetModelConfig(ctx, request); status.Code(err) != codes.Unavailable {
		t.Fatalf("Identity-authenticated call before snapshot = %v, want unavailable", err)
	}
	if got := service.calls.Load(); got != 0 {
		t.Fatalf("ModelConfig handler calls before snapshot = %d, want zero", got)
	}

	releaseIdentitySnapshotAndCheckReadiness(t, healthClient, releaseSnapshot)
	response, err := modelConfig.GetModelConfig(ctx, request)
	if err != nil || response.GetTotalContextBudgetTokens() != 8192 {
		t.Fatalf("Identity-authenticated model config after snapshot = %v, %v; want configured budget", response, err)
	}
	if got := service.calls.Load(); got != 1 {
		t.Fatalf("ModelConfig handler calls after snapshot = %d, want one", got)
	}
}

func TestLegacyHealthServerRemainsCompatibleWithTCPProbe(t *testing.T) {
	ca := transporttesting.NewCA(t)
	serverCredentials := ca.Issue(t, peertls.LLMIngressURI)
	clientCredentials := ca.IssueWithUsage(t, peertls.AppURI, x509.ExtKeyUsageClientAuth)
	healthStatus := health.NewServer()
	grpcServer := grpc.NewServer()
	healthpb.RegisterHealthServer(grpcServer, healthStatus)
	address := serveWorkloadModelConfigHTTP2(t, grpcServer, serverCredentials)
	client := newWorkloadModelConfigGRPCClient(t, address, clientCredentials, clientCredentials)
	healthClient := healthpb.NewHealthClient(client)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	response, err := healthClient.Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil || response.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("legacy overall health = %v, %v; want SERVING", response, err)
	}
	if _, err := healthClient.Check(ctx, &healthpb.HealthCheckRequest{Service: "liveness"}); status.Code(err) != codes.NotFound {
		t.Fatalf("legacy named liveness health = %v, want unknown service", err)
	}
	assertTCPProbePasses(t, address)
}

type delayedIdentitySnapshotPolicy struct {
	policypb.PolicyServiceClient
	release <-chan struct{}
	started chan<- struct{}
}

func (p *delayedIdentitySnapshotPolicy) WatchIdentities(
	ctx context.Context,
	request *policypb.WatchIdentitiesRequest,
	options ...grpc.CallOption,
) (grpc.ServerStreamingClient[policypb.WatchIdentitiesResponse], error) {
	stream, err := p.PolicyServiceClient.WatchIdentities(ctx, request, options...)
	if err != nil {
		return nil, err
	}
	p.started <- struct{}{}
	return &delayedIdentitySnapshotStream{ServerStreamingClient: stream, release: p.release}, nil
}

type delayedIdentitySnapshotStream struct {
	grpc.ServerStreamingClient[policypb.WatchIdentitiesResponse]
	release <-chan struct{}
}

func (s *delayedIdentitySnapshotStream) Recv() (*policypb.WatchIdentitiesResponse, error) {
	select {
	case <-s.release:
		return s.ServerStreamingClient.Recv()
	case <-s.Context().Done():
		return nil, s.Context().Err()
	}
}

// Subscribe before releasing the snapshot so the gated state and the transition are both observed.
func releaseIdentitySnapshotAndCheckReadiness(t *testing.T, client healthpb.HealthClient, release chan<- struct{}) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request := &healthpb.HealthCheckRequest{}
	watch, err := client.Watch(ctx, request)
	if err != nil {
		t.Fatalf("watch readiness: %v", err)
	}
	check := func(want healthpb.HealthCheckResponse_ServingStatus) {
		t.Helper()
		response, err := watch.Recv()
		if err != nil || response.GetStatus() != want {
			t.Fatalf("readiness watch = %v, %v; want %v", response.GetStatus(), err, want)
		}
		response, err = client.Check(ctx, request)
		if err != nil || response.GetStatus() != want {
			t.Fatalf("readiness probe = %v, %v; want %v", response.GetStatus(), err, want)
		}
	}
	check(healthpb.HealthCheckResponse_NOT_SERVING)
	close(release)
	check(healthpb.HealthCheckResponse_SERVING)
}

func assertTCPProbePasses(t *testing.T, address string) {
	t.Helper()
	connection, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		t.Fatalf("TCP liveness probe to %s: %v", address, err)
	}
	if err := connection.Close(); err != nil {
		t.Fatalf("close TCP liveness probe connection: %v", err)
	}
}

func TestWorkloadModelConfigGRPCRejectsUntrustedExpiredAndUnacceptedLeavesBeforeHandler(t *testing.T) {
	for _, test := range []struct {
		name                string
		workloadName        string
		prepare             func(t *testing.T, ca *transporttesting.CA, workload workloadauthtesting.Workload) peertls.Config
		mutate              func(t *testing.T, workload workloadauthtesting.Workload)
		wantUnauthenticated bool
	}{
		{
			name:         "untrusted leaf",
			workloadName: "llm-model-config-untrusted",
			prepare: func(t *testing.T, _ *transporttesting.CA, workload workloadauthtesting.Workload) peertls.Config {
				untrustedCA := transporttesting.NewCA(t)
				return untrustedCA.IssueWithUsage(t, workload.URI, x509.ExtKeyUsageClientAuth)
			},
		},
		{
			name:         "expired leaf",
			workloadName: "llm-model-config-expired",
			prepare: func(t *testing.T, ca *transporttesting.CA, workload workloadauthtesting.Workload) peertls.Config {
				now := time.Now().UTC()
				return ca.IssueWithValidity(
					t,
					workload.URI,
					now.Add(-2*time.Hour),
					now.Add(-time.Minute),
					x509.ExtKeyUsageClientAuth,
				)
			},
		},
		{
			name:                "rotated credential",
			workloadName:        "llm-model-config-unaccepted",
			wantUnauthenticated: true,
			prepare: func(t *testing.T, ca *transporttesting.CA, workload workloadauthtesting.Workload) peertls.Config {
				return ca.IssueWithUsage(t, workload.URI, x509.ExtKeyUsageClientAuth)
			},
			mutate: func(t *testing.T, workload workloadauthtesting.Workload) {
				workload.Issue(t, "ffffffffffffffffffffffffffffffff")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			workload := workloadauthtesting.NewWorkload(t, api, policyservice.ForTest(t, testPolicyNamespace, peertls.SessionsURI), testNamespace, test.workloadName)
			ca := transporttesting.NewCA(t)
			serverCredentials := ca.Issue(t, peertls.LLMIngressURI)
			trustedClientCredentials := ca.IssueWithUsage(t, workload.URI, x509.ExtKeyUsageClientAuth)
			invalidClientCredentials := test.prepare(t, ca, workload)
			resolver := workload.SVIDResolver(t, []string{testNamespace}, policyservice.ForTest(t, testPolicyNamespace, peertls.SessionsURI).View())
			service := &countedModelConfigService{delegate: &modelConfigService{models: map[string]*llmingressconfig.Model{
				"configured": {Model: proto.String("configured"), TotalContextBudgetTokens: proto.Int32(8192)},
			}}}
			grpcServer := newModelConfigServer(auth.AnySubject(resolver), service)
			address := serveWorkloadModelConfigHTTP2(t, grpcServer, serverCredentials)
			client := newWorkloadModelConfigGRPCClient(t, address, trustedClientCredentials, invalidClientCredentials)
			if test.mutate != nil {
				test.mutate(t, workload)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			_, err := modelconfigpb.NewModelConfigServiceClient(client).GetModelConfig(
				ctx,
				&modelconfigpb.GetModelConfigRequest{Model: "configured"},
			)
			if err == nil {
				t.Fatal("invalid workload leaf admitted")
			}
			if test.wantUnauthenticated && status.Code(err) != codes.Unauthenticated {
				t.Fatalf("unaccepted Environment credential status = %v, want unauthenticated", err)
			}
			if got := service.calls.Load(); got != 0 {
				t.Fatalf("ModelConfig handler calls = %d, want zero for invalid workload leaf", got)
			}
		})
	}
}

type countedModelConfigService struct {
	modelconfigpb.UnimplementedModelConfigServiceServer
	delegate modelconfigpb.ModelConfigServiceServer
	calls    atomic.Int32
}

func (s *countedModelConfigService) GetModelConfig(
	ctx context.Context,
	request *modelconfigpb.GetModelConfigRequest,
) (*modelconfigpb.GetModelConfigResponse, error) {
	s.calls.Add(1)
	return s.delegate.GetModelConfig(ctx, request)
}

func serveWorkloadModelConfigHTTP2(
	t *testing.T,
	grpcServer *grpc.Server,
	serverCredentials peertls.Config,
) string {
	t.Helper()
	tlsConfig, err := serverCredentials.WorkloadServerTLSConfigWithServices(peertls.LLMIngressURI, false)
	if err != nil {
		t.Fatal(err)
	}
	tlsConfig.NextProtos = []string{"h2"}
	listener := listenertest.Loopback(t)
	httpServer := &http.Server{
		Handler:   rpcHandler(grpcServer, http.NotFoundHandler()),
		TLSConfig: tlsConfig,
	}
	go func() {
		if err := httpServer.ServeTLS(listener, "", ""); err != nil && err != http.ErrServerClosed {
			t.Errorf("serve workload ModelConfig HTTP/2 listener: %v", err)
		}
	}()
	t.Cleanup(func() {
		_ = httpServer.Close()
		grpcServer.Stop()
	})
	return listener.Addr().String()
}

func newWorkloadModelConfigGRPCClient(
	t *testing.T,
	address string,
	trustedCredentials peertls.Config,
	clientLeaf peertls.Config,
) *grpc.ClientConn {
	t.Helper()
	tlsConfig, err := trustedCredentials.ClientTLSConfig(peertls.LLMIngressURI)
	if err != nil {
		t.Fatal(err)
	}
	clientCertificate, err := tls.LoadX509KeyPair(clientLeaf.CertFile, clientLeaf.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	tlsConfig = tlsConfig.Clone()
	tlsConfig.Certificates = nil
	tlsConfig.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		return &clientCertificate, nil
	}
	tlsConfig.NextProtos = []string{"h2"}
	return grpcserver.NewClient(t, address, grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
}
