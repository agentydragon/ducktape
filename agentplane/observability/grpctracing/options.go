// Package grpctracing configures OpenTelemetry and deadline labels for Agentplane gRPC connections.
package grpctracing

import (
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcdeadline"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// ServerOption instruments inbound gRPC calls and propagates W3C trace context.
func ServerOption() grpc.ServerOption {
	return grpc.StatsHandler(otelgrpc.NewServerHandler())
}

// ClientOptions adds trace propagation and method names on deadline errors to a service client's options.
// Interceptors supplied here run outside the deadline interceptors.
func ClientOptions(transport credentials.TransportCredentials, options ...grpc.DialOption) []grpc.DialOption {
	options = append(options,
		grpc.WithTransportCredentials(transport),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler()),
	)
	return append(options, rpcdeadline.LabelOptions()...)
}
