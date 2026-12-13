// Package rpcerrors adds client-side context to gRPC deadline errors.
package rpcerrors

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Deadline identifies the attempted RPC without changing non-deadline errors.
func Deadline(method string, err error) error {
	if err == nil || (!errors.Is(err, context.DeadlineExceeded) && status.Code(err) != codes.DeadlineExceeded) {
		return err
	}
	return fmt.Errorf("gRPC %s: %w", method, err)
}

// UnaryOption labels deadlines returned by unary calls.
func UnaryOption() grpc.DialOption {
	return grpc.WithChainUnaryInterceptor(func(ctx context.Context, method string, request, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		return Deadline(method, invoke(ctx, method, request, reply, cc, opts...))
	})
}

// StreamOption labels both stream setup and subsequent send/receive deadlines.
func StreamOption() grpc.DialOption {
	return grpc.WithChainStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		stream, err := streamer(ctx, desc, cc, method, opts...)
		if err != nil {
			return nil, Deadline(method, err)
		}
		return &clientStream{ClientStream: stream, method: method}, nil
	})
}

type clientStream struct {
	grpc.ClientStream
	method string
}

func (s *clientStream) SendMsg(m any) error { return Deadline(s.method, s.ClientStream.SendMsg(m)) }
func (s *clientStream) RecvMsg(m any) error { return Deadline(s.method, s.ClientStream.RecvMsg(m)) }
func (s *clientStream) CloseSend() error    { return Deadline(s.method, s.ClientStream.CloseSend()) }
