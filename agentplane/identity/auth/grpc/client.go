// Package workloadgrpc builds delegated gRPC calls without the ordinary Bearer fallback.
package workloadgrpc

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerrors"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/proto/delegation"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const maxTokenSize = 16384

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

// DialDelegated calls target using a service SVID or destination-audience token and an explicit per-call Delegation
// envelope. It has no ordinary Bearer interceptor and disables retries. The token file is read for each RPC so
// projected-token rotation is observed.
func DialDelegated(target, tokenPath string, timeout time.Duration, transport *peertls.ClientTLS, interceptors ClientInterceptors) (*grpc.ClientConn, error) {
	if target == "" || timeout <= 0 {
		return nil, errors.New("target and a positive timeout are required")
	}
	if err := transport.ValidateCaller(tokenPath, ""); err != nil {
		return nil, err
	}
	credentials, err := transport.Credentials()
	if err != nil {
		return nil, err
	}
	// Chain the fixed timeout first so caller interceptors always see the bounded context.
	unaryInterceptors := []grpc.UnaryClientInterceptor{withTimeout(timeout)}
	if interceptors.Unary != nil {
		unaryInterceptors = append(unaryInterceptors, interceptors.Unary)
	}
	clientOptions := []grpc.DialOption{
		grpc.WithTransportCredentials(credentials),
		observability.GRPCClientOption(), rpcerrors.UnaryOption(), rpcerrors.StreamOption(),
		grpc.WithPerRPCCredentials(delegatedCredentials{tokenPath: tokenPath, svid: transport.UsesSVID()}),
		grpc.WithChainUnaryInterceptor(unaryInterceptors...),
		grpc.WithDisableRetry(),
	}
	if interceptors.Stream != nil {
		clientOptions = append(clientOptions, grpc.WithChainStreamInterceptor(interceptors.Stream))
	}
	return grpc.NewClient(target, clientOptions...)
}

type delegatedCredentials struct {
	tokenPath string
	svid      bool
}

func (c delegatedCredentials) GetRequestMetadata(ctx context.Context, _ ...string) (map[string]string, error) {
	encoded, ok := ctx.Value(delegationContextKey{}).([]byte)
	if !ok || len(encoded) == 0 {
		return nil, ErrDelegationContext
	}
	metadata, _ := metadata.FromOutgoingContext(ctx)
	if len(metadata.Get("authorization")) != 0 || len(metadata.Get(auth.DelegationMetadataKey)) != 0 {
		return nil, ErrDelegationContext
	}
	if c.svid {
		return map[string]string{auth.DelegationMetadataKey: string(encoded)}, nil
	}
	data, err := os.ReadFile(c.tokenPath)
	if err != nil {
		return nil, &tokenFileError{message: "could not read the delegated bearer token file"}
	}
	token := strings.TrimSpace(string(data))
	if token == "" || len(token) > maxTokenSize || strings.ContainsAny(token, " \t\r\n") {
		return nil, &tokenFileError{message: "the delegated bearer token file is empty or invalid"}
	}
	return map[string]string{
		"authorization":            auth.DelegatedScheme + " " + token,
		auth.DelegationMetadataKey: string(encoded),
	}, nil
}

func (c delegatedCredentials) RequireTransportSecurity() bool { return c.svid }

type tokenFileError struct{ message string }

func (e *tokenFileError) Error() string { return e.message }

func (e *tokenFileError) GRPCStatus() *status.Status { return status.New(codes.Unavailable, e.message) }

func withTimeout(timeout time.Duration) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, request, reply any, connection *grpc.ClientConn, invoker grpc.UnaryInvoker, options ...grpc.CallOption) error {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return invoker(ctx, method, request, reply, connection, options...)
	}
}

var _ credentials.PerRPCCredentials = delegatedCredentials{}
