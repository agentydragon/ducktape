package status

import (
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

func TestGRPCHealthProbeUsesServingStatus(t *testing.T) {
	server := grpc.NewServer()
	healthServer := health.NewServer()
	healthpb.RegisterHealthServer(server, healthServer)
	target := grpcserver.Serve(t, server)
	connection, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	checker, err := New([]Probe{GRPCHealthProbe("grpc", healthpb.NewHealthClient(connection))}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, serving := range []healthpb.HealthCheckResponse_ServingStatus{healthpb.HealthCheckResponse_SERVING, healthpb.HealthCheckResponse_NOT_SERVING} {
		healthServer.SetServingStatus("", serving)
		result := checker.CheckAll(t.Context())[0]
		if serving == healthpb.HealthCheckResponse_SERVING {
			if result.State != "ok" || result.Detail != nil {
				t.Fatalf("serving result = %+v", result)
			}
		} else if result.State != "down" || result.Detail == nil || !strings.Contains(*result.Detail, "NOT_SERVING") {
			t.Fatalf("not-serving result = %+v", result)
		}
	}
	server.Stop()
	result := checker.CheckAll(t.Context())[0]
	if result.State != "down" || result.Detail == nil || !strings.Contains(*result.Detail, "Unavailable") {
		t.Fatalf("unavailable result = %+v", result)
	}
}
