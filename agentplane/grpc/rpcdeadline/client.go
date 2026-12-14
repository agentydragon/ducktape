// Package rpcdeadline bounds unary gRPC calls and names the RPC in deadline errors.
package rpcdeadline

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// UnaryTimeout bounds one unary invocation by the configured timeout or the caller's
// earlier deadline. Apply it before interceptors that need the bounded context.
func UnaryTimeout(timeout time.Duration) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, request, reply any, conn *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		return invoke(ctx, method, request, reply, conn, opts...)
	}
}

// Label identifies the attempted RPC without changing non-deadline errors.
func Label(method string, err error) error {
	if err == nil || (!errors.Is(err, context.DeadlineExceeded) && status.Code(err) != codes.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("gRPC %s: %w", method, err)
}

// LabelOptions adds method names to deadline errors without setting any deadlines.
func LabelOptions() []grpc.DialOption {
	return []grpc.DialOption{
		grpc.WithChainUnaryInterceptor(labelUnary),
		grpc.WithChainStreamInterceptor(labelStream),
	}
}

func labelUnary(ctx context.Context, method string, request, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	return Label(method, invoke(ctx, method, request, reply, cc, opts...))
}

func labelStream(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, start grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	stream, err := start(ctx, desc, cc, method, opts...)
	if err != nil {
		return nil, Label(method, err)
	}
	return &clientStream{ClientStream: stream, method: method}, nil
}

type clientStream struct {
	grpc.ClientStream
	method string
}

func (s *clientStream) SendMsg(m any) error { return Label(s.method, s.ClientStream.SendMsg(m)) }
func (s *clientStream) RecvMsg(m any) error { return Label(s.method, s.ClientStream.RecvMsg(m)) }
func (s *clientStream) CloseSend() error    { return Label(s.method, s.ClientStream.CloseSend()) }
