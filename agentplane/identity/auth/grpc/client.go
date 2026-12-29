// Package workloadgrpc builds delegated gRPC calls without the ordinary Bearer fallback.
package workloadgrpc

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/rpcdeadline"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/agentydragon/ducktape/agentplane/proto/delegation"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
)

var ErrDelegationContext = errors.New("delegation context is missing or duplicated")

type delegationContextKey struct{}

// WithDelegation adds one validated delegation envelope to the call context. It rejects raw auth
// metadata so the client cannot accidentally combine delegated credentials with Bearer auth.
func WithDelegation(ctx context.Context, envelope *delegation.Delegation) (context.Context, error) {
	if _, exists := ctx.Value(delegationContextKey{}).([]byte); exists {
		return nil, ErrDelegationContext
	}
	metadata, _ := metadata.FromOutgoingContext(ctx)
	if len(metadata.Get("authorization")) != 0 || len(metadata.Get(auth.DelegationMetadataKey)) != 0 {
		return nil, ErrDelegationContext
	}
	encoded, err := auth.MarshalDelegation(envelope)
	if err != nil {
		return nil, err
	}
	return context.WithValue(ctx, delegationContextKey{}, encoded), nil
}

// ClientInterceptors are call interceptors that construct the per-call delegation envelope. They are
// composed after the timeout interceptor and share the same delegated per-RPC credentials.
type ClientInterceptors struct {
	Unary  grpc.UnaryClientInterceptor
	Stream grpc.StreamClientInterceptor
}

// DialDelegated calls target using a service SVID and an explicit per-call Delegation envelope. It has no ordinary
// Bearer interceptor and disables retries.
func DialDelegated(target string, timeout time.Duration, transport *peertls.ClientTLS, interceptors ClientInterceptors) (*grpc.ClientConn, error) {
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
	// Chain the fixed timeout first so caller interceptors always see the bounded context.
	unaryInterceptors := []grpc.UnaryClientInterceptor{rpcdeadline.UnaryTimeout(timeout)}
	if interceptors.Unary != nil {
		unaryInterceptors = append(unaryInterceptors, interceptors.Unary)
	}
	clientOptions := grpctracing.ClientOptions(credentials,
		grpc.WithPerRPCCredentials(delegatedCredentials{}),
		grpc.WithDisableRetry(),
	)
	clientOptions = append(clientOptions, grpc.WithChainUnaryInterceptor(unaryInterceptors...))
	if interceptors.Stream != nil {
		clientOptions = append(clientOptions, grpc.WithChainStreamInterceptor(interceptors.Stream))
	}
	return grpc.NewClient(target, clientOptions...)
}

type delegatedCredentials struct{}

func (delegatedCredentials) GetRequestMetadata(ctx context.Context, _ ...string) (map[string]string, error) {
	encoded, ok := ctx.Value(delegationContextKey{}).([]byte)
	if !ok || len(encoded) == 0 {
		return nil, ErrDelegationContext
	}
	metadata, _ := metadata.FromOutgoingContext(ctx)
	if len(metadata.Get("authorization")) != 0 || len(metadata.Get(auth.DelegationMetadataKey)) != 0 {
		return nil, ErrDelegationContext
	}
	return map[string]string{auth.DelegationMetadataKey: string(encoded)}, nil
}

func (delegatedCredentials) RequireTransportSecurity() bool { return true }

var _ credentials.PerRPCCredentials = delegatedCredentials{}
