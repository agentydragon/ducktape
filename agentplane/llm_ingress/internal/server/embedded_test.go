package server

import (
	"context"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

func unset(t *testing.T, name string) {
	t.Helper()
	value, set := os.LookupEnv(name)
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if set {
			_ = os.Setenv(name, value)
		} else {
			_ = os.Unsetenv(name)
		}
	})
}

func TestEmbeddingDoesNotRequireInferenceConfigOrModelKeyWhenDisabled(t *testing.T) {
	unset(t, configFileEnv)
	t.Setenv(liteLLMKeyEnv, "")
	service, err := LoadEmbeddedIfConfigured()
	if err != nil {
		t.Fatal(err)
	}
	if service != nil {
		t.Fatal("loaded inference without its settings file")
	}
}

func TestEmbeddedInferenceUsesTheEgressReaderAndServedNamespaces(t *testing.T) {
	policy, peer := workloadauthtesting.PolicyWithWorkloadReader(t, api, testPolicyNamespace, peertls.SessionsURI, peertls.EgressProxyURI, []string{testNamespace})
	workload := workloadauthtesting.NewIdentityWorkload(t, api, policy, testNamespace, "embedded-current").Workload
	outside := workloadauthtesting.NewIdentityWorkload(t, api, policy, "embedded-outside", "embedded-other").Workload
	connection, err := peer.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	ca := transporttesting.NewCA(t)
	cert := ca.Issue(t, peertls.LLMIngressURI)
	backend := newFakeLiteLLM()
	backendServer := newBackendServer(t, backend)
	service := &EmbeddedService{config: config{
		AllowedServiceAccountNamespaces: []string{testNamespace},
		LiteLLMURL:                      backendServer.URL,
		LiteLLMKey:                      testBackendKey,
		Attribution:                     defaultAttribution(),
		RPC: listener.Config{
			ListenAddress: "127.0.0.1:0",
			TLS:           &listener.TLS{CertFile: cert.CertFile, KeyFile: cert.KeyFile},
			Auth:          []*listener.SPIFFEAuth{{CAFile: ca.RootFile}},
		},
	}}
	server, grpcServer, closeIdle, err := service.NewHTTPServer(policypb.NewPolicyServiceClient(connection), policy.View())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeIdle)
	t.Cleanup(grpcServer.Stop)
	address, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if err := server.ServeTLS(address, "", ""); err != nil && err != http.ErrServerClosed {
			t.Errorf("serve embedded inference: %v", err)
		}
	}()
	t.Cleanup(func() { _ = server.Close() })

	probe := func(uri string, want int) {
		t.Helper()
		clientTLS, err := ca.Issue(t, uri).ClientTLSConfig(peertls.LLMIngressURI)
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: clientTLS}}
		defer client.CloseIdleConnections()
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://"+address.Addr().String()+"/v1/responses", strings.NewReader(`{"model":"test"}`))
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != want {
			t.Fatalf("embedded workload response = %s, want %d", response.Status, want)
		}
	}
	probe(workload.URI, http.StatusOK)
	probe(outside.URI, http.StatusUnauthorized)
	workload.Revoke(t)
	probe(workload.URI, http.StatusUnauthorized)
	if got := len(backend.snapshotRequests()); got != 1 {
		t.Fatalf("upstream requests = %d, want only the allowed workload", got)
	}
}

func TestIdentityReadinessGateIsExplicitAndTracksTheSnapshot(t *testing.T) {
	_, status := newModelConfigServerWithHealth(auth.Public(), &modelConfigService{})
	service := &EmbeddedService{healthStatus: status}
	check := func(want healthpb.HealthCheckResponse_ServingStatus) {
		t.Helper()
		response, err := status.Check(t.Context(), &healthpb.HealthCheckRequest{})
		if err != nil || response.GetStatus() != want {
			t.Fatalf("overall health = %v, %v; want %v", response.GetStatus(), err, want)
		}
	}
	// The standalone service used the default SERVING status; the central proxy opts into the gate.
	check(healthpb.HealthCheckResponse_SERVING)

	release := make(chan struct{})
	if err := service.GateIdentityReadiness(t.Context(), func(ctx context.Context) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}); err != nil {
		t.Fatal(err)
	}
	check(healthpb.HealthCheckResponse_NOT_SERVING)
	close(release)
	waitForHealth(t, status, healthpb.HealthCheckResponse_SERVING)
	if service.Ready() {
		t.Fatal("inference listener became ready before entering its accept loop")
	}
	service.listenerReady.Store(true)
	if !service.Ready() {
		t.Fatal("inference listener did not become ready after identity and listener readiness")
	}
	service.stopHealthGate()
	check(healthpb.HealthCheckResponse_SERVING)
}

func TestReadyListenerMarksTheAcceptLoop(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	ready := make(chan struct{})
	wrapped := &readyListener{Listener: listener, ready: func() { close(ready) }}
	accepted := make(chan error, 1)
	go func() {
		_, err := wrapped.Accept()
		accepted <- err
	}()
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("accept loop did not mark the listener ready")
	}
	_ = listener.Close()
	select {
	case <-accepted:
	case <-time.After(time.Second):
		t.Fatal("accept loop did not stop after closing its listener")
	}
}

func waitForHealth(t *testing.T, status *health.Server, want healthpb.HealthCheckResponse_ServingStatus) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		response, err := status.Check(t.Context(), &healthpb.HealthCheckRequest{})
		if err == nil && response.GetStatus() == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	response, err := status.Check(t.Context(), &healthpb.HealthCheckRequest{})
	t.Fatalf("overall health = %v, %v; want %v", response.GetStatus(), err, want)
}

func TestShutdownDoesNotChangeStandaloneHealthContract(t *testing.T) {
	grpcServer, status := newModelConfigServerWithHealth(auth.Public(), &modelConfigService{})
	service := &EmbeddedService{healthStatus: status}
	if err := service.Shutdown(t.Context(), &http.Server{}, grpcServer); err != nil {
		t.Fatal(err)
	}
	if service.Ready() {
		t.Fatal("listener remained ready after shutdown")
	}
	response, err := status.Check(t.Context(), &healthpb.HealthCheckRequest{})
	if err != nil || response.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("standalone overall health after shutdown = %v, %v; want SERVING", response.GetStatus(), err)
	}
}
