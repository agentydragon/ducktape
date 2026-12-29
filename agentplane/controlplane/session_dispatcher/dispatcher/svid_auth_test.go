package dispatcher

import (
	"context"
	"crypto/x509"
	"net/http"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/httptls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const workloadTestNamespace = "workload-test"

type svidAdmissionProbe struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
	t        *testing.T
	identity auth.IdentityPrincipal
	calls    int
}

func (p *svidAdmissionProbe) check(ctx context.Context) error {
	p.t.Helper()
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	identity, ok := admission.(auth.IdentityAdmission)
	want := auth.IdentityPrincipal{Identity: p.identity.Identity, Workload: auth.Workload{
		CredentialURI: p.identity.Workload.CredentialURI, Environment: auth.Environment{UID: p.identity.Workload.Environment.UID},
	}}
	if !ok || identity.Caller != want {
		p.t.Errorf("admitted caller = %+v, want Identity subject %+v", admission, want)
	}
	p.calls++
	return nil
}

func (p *svidAdmissionProbe) ListSessions(ctx context.Context, _ *dispatcherpb.ListSessionsRequest) (*dispatcherpb.ListSessionsResponse, error) {
	if err := p.check(ctx); err != nil {
		return nil, err
	}
	return &dispatcherpb.ListSessionsResponse{}, nil
}

func (p *svidAdmissionProbe) WatchDispatches(
	_ *dispatcherpb.WatchDispatchesRequest,
	stream grpc.ServerStreamingServer[dispatcherpb.WatchDispatchesResponse],
) error {
	if err := auth.RevalidateStream(stream.Context()); err != nil {
		return err
	}
	if err := p.check(stream.Context()); err != nil {
		return err
	}
	return stream.Send(&dispatcherpb.WatchDispatchesResponse{
		Frame: &dispatcherpb.WatchDispatchesResponse_CaughtUp{CaughtUp: &dispatcherpb.CaughtUp{}},
	})
}

func newSVIDFixture(t *testing.T) (workloadauthtesting.Workload, auth.Methods, *transporttesting.CA, peertls.Config) {
	t.Helper()
	api := kubeapiserver.StartForTest(t)
	namespaces := []string{workloadTestNamespace}
	policy := policyservicetesting.NewWithWorkloadReader(t, workloadTestNamespace, peertls.SessionsURI, peertls.SessionsURI, namespaces)
	peer := policy.Peer()
	workload := workloadauthtesting.NewWorkload(t, api, policy, workloadTestNamespace, "environment-a")
	policyConnection, err := peer.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = policyConnection.Close() })
	svids, err := policyservice.PolicyScopedSVIDResolver(policypb.NewPolicyServiceClient(policyConnection), policy.View())
	if err != nil {
		t.Fatal(err)
	}
	ca := transporttesting.NewCA(t)
	serverCredential := ca.IssueWithUsage(t, peertls.SessionDispatcherURI, x509.ExtKeyUsageServerAuth)
	return workload, Methods(auth.AnySubject(svids)), ca, serverCredential
}

func TestMethodsResolveEnvironmentSVIDAndRevalidateStream(t *testing.T) {
	workload, methods, ca, serverCredential := newSVIDFixture(t)

	serverTLS, err := serverCredential.WorkloadServerTLSConfig(peertls.SessionDispatcherURI)
	if err != nil {
		t.Fatal(err)
	}
	connState, err := httptls.ConfigureServerExpiry(serverTLS)
	if err != nil {
		t.Fatal(err)
	}
	serverTLS.NextProtos = []string{"h2", "http/1.1"}
	clientCredential := ca.Issue(t, workload.URI)
	clientTLS, err := clientCredential.ClientTLSConfig(peertls.SessionDispatcherURI)
	if err != nil {
		t.Fatal(err)
	}
	listener := listenertest.Loopback(t)
	probe := &svidAdmissionProbe{t: t, identity: workload.Subject}
	server := grpc.NewServer(append(methods.ServerOptions(time.Second), grpc.Creds(credentials.NewTLS(serverTLS)))...)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, probe)
	httpServer := &http.Server{
		Handler:   server,
		TLSConfig: serverTLS, ConnState: connState,
	}
	go func() { _ = httpServer.ServeTLS(listener, "", "") }()
	t.Cleanup(func() {
		_ = httpServer.Close()
		server.Stop()
	})

	connection := grpcserver.NewClient(t,
		listener.Addr().String(),
		grpc.WithTransportCredentials(credentials.NewTLS(clientTLS)),
		grpc.WithNoProxy(),
	)
	client := dispatcherpb.NewSessionDispatcherServiceClient(connection)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	mixed := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer forged-backend-token")
	if _, err := client.ListSessions(mixed, &dispatcherpb.ListSessionsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("certificate plus bearer = %v, want Unauthenticated", err)
	}
	if probe.calls != 0 {
		t.Fatalf("mixed credentials reached handler %d times", probe.calls)
	}
	ctx = metadata.AppendToOutgoingContext(ctx, "x-agentplane-subject", "attacker/forged")
	if _, err := client.ListSessions(ctx, &dispatcherpb.ListSessionsRequest{}); err != nil {
		t.Fatal(err)
	}
	watch, err := client.WatchDispatches(ctx, &dispatcherpb.WatchDispatchesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := watch.Recv(); err != nil {
		t.Fatal(err)
	}
	if probe.calls != 2 {
		t.Fatalf("handler calls = %d, want 2", probe.calls)
	}

	workload.Revoke(t)
	if _, err := client.ListSessions(ctx, &dispatcherpb.ListSessionsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("deleted Environment SVID status = %v, want Unauthenticated", err)
	}
	if probe.calls != 2 {
		t.Fatalf("deleted Environment reached handler; calls = %d", probe.calls)
	}
}

func TestSVIDListenerNeverAcceptsBearerOrDelegationWithoutItsOwnGrant(t *testing.T) {
	workload, methods, ca, serverCredential := newSVIDFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const bearerToken = "retired-workload-token"
	listenerConfig := &listenerconfig.Listener{
		ListenAddress: new(":8080"),
		Tls:           &listenerconfig.TLS{CertFile: new(serverCredential.CertFile), KeyFile: new(serverCredential.KeyFile)},
		Spiffe:        &listenerconfig.SpiffeAuth{CaFile: new(ca.RootFile)},
	}
	serverCredentials, err := listener.ServerCredentials(listenerConfig, peertls.SessionDispatcherURI)
	if err != nil {
		t.Fatal(err)
	}
	probe := &svidAdmissionProbe{t: t, identity: workload.Subject}
	server := grpc.NewServer(append(methods.ServerOptions(time.Second), grpc.Creds(serverCredentials))...)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, probe)
	serverAddr := grpcserver.Serve(t, server)

	validClient := ca.Issue(t, workload.URI)
	validClientTLS, err := validClient.ClientTLSConfig(peertls.SessionDispatcherURI)
	if err != nil {
		t.Fatal(err)
	}
	validClientConn := grpcserver.NewClient(t, serverAddr, grpc.WithTransportCredentials(credentials.NewTLS(validClientTLS)), grpc.WithNoProxy())
	client := dispatcherpb.NewSessionDispatcherServiceClient(validClientConn)
	if _, err := client.ListSessions(ctx, &dispatcherpb.ListSessionsRequest{}); err != nil {
		t.Fatalf("Environment SVID call = %v", err)
	}

	noCertificateTLS := validClientTLS.Clone()
	noCertificateTLS.Certificates = nil
	noCertificateTLS.GetClientCertificate = nil
	bearerConn := grpcserver.NewClient(t, serverAddr, grpc.WithTransportCredentials(credentials.NewTLS(noCertificateTLS)), grpc.WithNoProxy())
	bearerContext := metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer "+bearerToken))
	if _, err := dispatcherpb.NewSessionDispatcherServiceClient(bearerConn).ListSessions(bearerContext, &dispatcherpb.ListSessionsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bearer without certificate = %v, want Unauthenticated", err)
	}

	if _, err := client.ListSessions(bearerContext, &dispatcherpb.ListSessionsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("certificate and bearer call = %v, want Unauthenticated", err)
	}
	delegationContext := metadata.NewOutgoingContext(ctx, metadata.Pairs(auth.DelegationMetadataKey, "delegation-envelope"))
	if _, err := client.ListSessions(delegationContext, &dispatcherpb.ListSessionsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("certificate and delegation call = %v, want Unauthenticated", err)
	}
	for _, invalidRuntimeURI := range []string{
		"spiffe://agentplane/" + workloadTestNamespace + "/missing-environment/credential",
		"spiffe://agentplane/unserved/test-runner/00000000000000000000000000000001",
	} {
		invalidClient := ca.Issue(t, invalidRuntimeURI)
		invalidClientTLS, err := invalidClient.ClientTLSConfig(peertls.SessionDispatcherURI)
		if err != nil {
			t.Fatal(err)
		}
		invalidClientConn := grpcserver.NewClient(t, serverAddr, grpc.WithTransportCredentials(credentials.NewTLS(invalidClientTLS)), grpc.WithNoProxy())
		if _, err := dispatcherpb.NewSessionDispatcherServiceClient(invalidClientConn).ListSessions(ctx, &dispatcherpb.ListSessionsRequest{}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("invalid SVID without bearer = %v, want Unauthenticated", err)
		}
		if _, err := dispatcherpb.NewSessionDispatcherServiceClient(invalidClientConn).ListSessions(bearerContext, &dispatcherpb.ListSessionsRequest{}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("invalid SVID with retired bearer = %v, want Unauthenticated", err)
		}
	}
	if probe.calls != 1 {
		t.Fatalf("handler calls = %d, want only the valid SVID call", probe.calls)
	}
}
