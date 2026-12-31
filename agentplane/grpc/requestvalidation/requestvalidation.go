// Package requestvalidation refuses requests that break their protovalidate rules before a handler sees them.
package requestvalidation

import (
	"context"
	"errors"
	"fmt"

	"buf.build/go/protovalidate"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// ServerOptions checks every unary request and every message a stream receives. Install them after
// actionstatus.Mark, so a refused request is a marked reply rather than a transport failure.
func ServerOptions() []grpc.ServerOption {
	return []grpc.ServerOption{grpc.ChainUnaryInterceptor(unary), grpc.ChainStreamInterceptor(stream)}
}

func unary(ctx context.Context, request any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if err := check(request); err != nil {
		return nil, err
	}
	return handler(ctx, request)
}

func stream(server any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	return handler(server, checkedStream{ss})
}

type checkedStream struct{ grpc.ServerStream }

func (s checkedStream) RecvMsg(m any) error {
	if err := s.ServerStream.RecvMsg(m); err != nil {
		return err
	}
	return check(m)
}

func check(message any) error {
	m, ok := message.(proto.Message)
	if !ok {
		return status.Errorf(codes.Internal, "request validation got %T, not a protobuf message", message)
	}
	return Validate(m)
}

// Validate checks the protobuf rules and returns a gRPC status on failure.
func Validate(m proto.Message) error {
	err := protovalidate.Validate(m)
	var violations *protovalidate.ValidationError
	if errors.As(err, &violations) {
		return status.Error(codes.InvalidArgument, violations.Error())
	}
	if err != nil {
		return status.Error(codes.Internal, fmt.Sprintf("check %s rules: %v", m.ProtoReflect().Descriptor().FullName(), err))
	}
	return nil
}
