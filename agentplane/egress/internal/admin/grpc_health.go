package admin

import (
	"context"

	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

// LivenessService is the service name of the liveness verdict in a health Check.
const LivenessService = "livez"

// Probes is the standard gRPC health service, for Kubernetes' native probes and for a caller that
// wants the verdict alone. It admits every caller, because the kubelet sends no bearer; GetHealth is
// the authenticated call that carries the facts.
//
// The empty service is readiness: SERVING while policy and admission writes are available.
// The `livez` service is liveness: SERVING while the process answers. Watch is not served.
type Probes struct {
	healthpb.UnimplementedHealthServer
	index   Index
	history HistoryHealth
}

func NewProbes(index Index, history HistoryHealth) *Probes {
	return &Probes{index: index, history: history}
}

func (p *Probes) Check(_ context.Context, request *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	var serving bool
	switch request.GetService() {
	case "":
		serving = p.index.Status().Available && writeAvailable(p.history.Health().Available)
	case LivenessService:
		serving = true
	default:
		return nil, status.Error(codes.NotFound, "unknown service")
	}
	if serving {
		return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
	}
	return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_NOT_SERVING}, nil
}

func writeAvailable(available *bool) bool { return available != nil && *available }
