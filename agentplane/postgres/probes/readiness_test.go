package probes

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

// Readiness is the health service every Agentplane service shares, so its service names and the
// Dependency gate it adds are checked here rather than once per service.
func TestCheckAnswersOnlyReadinessAndLiveness(t *testing.T) {
	probes := NewReadiness(func(context.Context) bool { return true })

	if _, err := probes.Check(context.Background(), &healthpb.HealthCheckRequest{Service: "test-unknown"}); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown service: got %v, want NotFound", err)
	}
}

func TestReadinessNeedsTheServicesOwnVerdictAndEveryDependency(t *testing.T) {
	serving, notServing := healthpb.HealthCheckResponse_SERVING, healthpb.HealthCheckResponse_NOT_SERVING
	ready := Dependency{Name: "test-ready", Ready: func() bool { return true }}
	failing := Dependency{Name: "test-failing", Ready: func() bool { return false }, Facts: func() []any { return []any{"attempts", 3} }}

	for _, test := range []struct {
		name         string
		verdict      func(context.Context) bool
		dependencies []Dependency
		want         healthpb.HealthCheckResponse_ServingStatus
	}{
		{"no dependency", func(context.Context) bool { return true }, nil, serving},
		{"dependency ready", func(context.Context) bool { return true }, []Dependency{ready, ready}, serving},
		{"dependency failing", func(context.Context) bool { return true }, []Dependency{ready, failing}, notServing},
		{"service verdict failing", func(context.Context) bool { return false }, []Dependency{ready}, notServing},
	} {
		t.Run(test.name, func(t *testing.T) {
			probes := NewReadiness(test.verdict, test.dependencies...)

			response, err := probes.Check(context.Background(), &healthpb.HealthCheckRequest{})
			if err != nil || response.GetStatus() != test.want {
				t.Errorf("readiness = %v, %v; want %v", response.GetStatus(), err, test.want)
			}
			// A dependency outage is waited out, never restarted, so liveness ignores it.
			liveness, err := probes.Check(context.Background(), &healthpb.HealthCheckRequest{Service: LivenessService})
			if err != nil || liveness.GetStatus() != serving {
				t.Errorf("liveness = %v, %v; want SERVING", liveness.GetStatus(), err)
			}
		})
	}
}
