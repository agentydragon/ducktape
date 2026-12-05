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

func TestNamedReadinessServiceHasAnIndependentVerdict(t *testing.T) {
	serving, notServing := healthpb.HealthCheckResponse_SERVING, healthpb.HealthCheckResponse_NOT_SERVING
	mainReady := false
	namedReady := true
	probes := NewReadiness(func(context.Context) bool { return mainReady })
	if err := probes.AddReadinessService(ReadinessService{
		Name:  "inference",
		Ready: func(context.Context) bool { return namedReady },
	}); err != nil {
		t.Fatal(err)
	}

	check := func(service string, want healthpb.HealthCheckResponse_ServingStatus) {
		t.Helper()
		response, err := probes.Check(context.Background(), &healthpb.HealthCheckRequest{Service: service})
		if err != nil || response.GetStatus() != want {
			t.Errorf("service %q readiness = %v, %v; want %v", service, response.GetStatus(), err, want)
		}
	}
	check("", notServing)
	check("inference", serving)

	namedReady = false
	check("inference", notServing)
	// A named endpoint's failure does not affect the service's main readiness.
	mainReady = true
	check("", serving)

	probes.Drain()
	check("inference", notServing)
	check(LivenessService, serving)
}

func TestReadinessServiceRegistrationRejectsReservedAndDuplicateNames(t *testing.T) {
	probes := NewReadiness(func(context.Context) bool { return true })
	ready := func(context.Context) bool { return true }
	for _, name := range []string{"", LivenessService} {
		if err := probes.AddReadinessService(ReadinessService{Name: name, Ready: ready}); err == nil {
			t.Errorf("registered reserved readiness name %q", name)
		}
	}
	service := ReadinessService{Name: "inference", Ready: ready}
	if err := probes.AddReadinessService(service); err != nil {
		t.Fatal(err)
	}
	if err := probes.AddReadinessService(service); err == nil {
		t.Fatal("registered a duplicate readiness service")
	}
}
