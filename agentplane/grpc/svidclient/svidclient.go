// Package svidclient dials Agentplane services with the caller's service SVID (agentplane/docs/grpc_services.md).
package svidclient

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/rpcdeadline"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// Dial opens a connection authenticated by the service SVID in transport; unary calls end after timeout. It
// disables retries because the caller must reconcile a mutation whose outcome is unknown. The connection
// opens on the first call. Extra options can override the transport. Caller interceptors compose with
// the timeout and the authorization guard through gRPC's interceptor chains.
func Dial(target string, timeout time.Duration, transport *peertls.ClientTLS, options ...grpc.DialOption) (*grpc.ClientConn, error) {
	if target == "" || timeout <= 0 {
		return nil, errors.New("target and a positive timeout are required")
	}
	if err := transport.ValidateCaller(""); err != nil {
		return nil, err
	}
	credentials, err := transport.Credentials()
	if err != nil {
		return nil, err
	}
	return grpc.NewClient(target, append(grpctracing.ClientOptions(credentials,
		grpc.WithChainUnaryInterceptor(rpcdeadline.UnaryTimeout(timeout), unaryNoAuthorization),
		grpc.WithChainStreamInterceptor(streamNoAuthorization),
		grpc.WithDisableRetry(),
	), options...)...)
}

// refuseAuthorization keeps a caller-supplied authorization header from riding on an SVID-authenticated call.
func refuseAuthorization(ctx context.Context) error {
	md, _ := metadata.FromOutgoingContext(ctx)
	if len(md.Get("authorization")) != 0 {
		return status.Error(codes.Unauthenticated, "service SVID calls cannot carry authorization metadata")
	}
	return nil
}

func unaryNoAuthorization(ctx context.Context, method string, request, reply any, connection *grpc.ClientConn, invoker grpc.UnaryInvoker, options ...grpc.CallOption) error {
	if err := refuseAuthorization(ctx); err != nil {
		return err
	}
	return invoker(ctx, method, request, reply, connection, options...)
}

func streamNoAuthorization(ctx context.Context, description *grpc.StreamDesc, connection *grpc.ClientConn, method string, streamer grpc.Streamer, options ...grpc.CallOption) (grpc.ClientStream, error) {
	if err := refuseAuthorization(ctx); err != nil {
		return nil, err
	}
	return streamer(ctx, description, connection, method, options...)
}
