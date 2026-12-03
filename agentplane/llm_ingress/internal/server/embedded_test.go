package server

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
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
	service.stopHealthGate()
	check(healthpb.HealthCheckResponse_SERVING)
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
	response, err := status.Check(t.Context(), &healthpb.HealthCheckRequest{})
	if err != nil || response.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("standalone overall health after shutdown = %v, %v; want SERVING", response.GetStatus(), err)
	}
}
