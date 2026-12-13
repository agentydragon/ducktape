package grpcserver

import (
	"context"

	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// RegisterHealthProbe runs probe on the incoming context of Check and Watch.
// Each successful RPC returns one SERVING response.
func RegisterHealthProbe(server *grpc.Server, probe func(context.Context) error) {
	healthpb.RegisterHealthServer(server, healthProbe{probe: probe})
}

type healthProbe struct {
	healthpb.UnimplementedHealthServer
	probe func(context.Context) error
}

func (h healthProbe) Check(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	if err := h.probe(ctx); err != nil {
		return nil, err
	}
	return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
}

func (h healthProbe) Watch(req *healthpb.HealthCheckRequest, stream grpc.ServerStreamingServer[healthpb.HealthCheckResponse]) error {
	response, err := h.Check(stream.Context(), req)
	if err != nil {
		return err
	}
	return stream.Send(response)
}

// HealthCall exercises one RPC through the supplied client's interceptors.
type HealthCall struct {
	Method string
	Call   func(context.Context) error
}

// HealthCalls pairs a unary Check with a Watch that reads the first response.
// Opening the stream alone can succeed even when the server rejects the call.
func HealthCalls(client healthpb.HealthClient) []HealthCall {
	return []HealthCall{
		{healthpb.Health_Check_FullMethodName, func(ctx context.Context) error {
			_, err := client.Check(ctx, &healthpb.HealthCheckRequest{})
			return err
		}},
		{healthpb.Health_Watch_FullMethodName, func(ctx context.Context) error {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			stream, err := client.Watch(ctx, &healthpb.HealthCheckRequest{})
			if err != nil {
				return err
			}
			_, err = stream.Recv()
			return err
		}},
	}
}
