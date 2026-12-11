package rpcerrors

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

type blockingHealth struct {
	healthpb.UnimplementedHealthServer
}

func (blockingHealth) Check(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (blockingHealth) Watch(_ *healthpb.HealthCheckRequest, stream grpc.ServerStreamingServer[healthpb.HealthCheckResponse]) error {
	<-stream.Context().Done()
	return stream.Context().Err()
}

func TestClientDeadlinesNameTheUnaryAndStreamingRPC(t *testing.T) {
	server := grpc.NewServer()
	healthpb.RegisterHealthServer(server, blockingHealth{})
	conn, err := grpc.NewClient(grpcserver.Serve(t, server), grpc.WithTransportCredentials(insecure.NewCredentials()), UnaryOption(), StreamOption())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := healthpb.NewHealthClient(conn)
	for _, tc := range []struct {
		name, method string
		call         func(context.Context) error
	}{
		{"unary", "/grpc.health.v1.Health/Check", func(ctx context.Context) error {
			_, err := client.Check(ctx, &healthpb.HealthCheckRequest{})
			return err
		}},
		{"stream", "/grpc.health.v1.Health/Watch", func(ctx context.Context) error {
			stream, err := client.Watch(ctx, &healthpb.HealthCheckRequest{})
			if err != nil {
				return err
			}
			_, err = stream.Recv()
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			err := tc.call(ctx)
			if status.Code(err) != codes.DeadlineExceeded || !strings.Contains(err.Error(), tc.method) {
				t.Fatalf("error = %v, want DeadlineExceeded naming %s", err, tc.method)
			}
		})
	}
}

func TestDeadlinePreservesOtherErrorsAndContext(t *testing.T) {
	for _, err := range []error{nil, io.EOF, context.Canceled, status.Error(codes.NotFound, "missing")} {
		if got := Deadline("/service/method", err); got != err {
			t.Errorf("got %v, want unchanged %v", got, err)
		}
	}
	if err := Deadline("/service/method", context.DeadlineExceeded); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wrapped deadline does not retain cause: %v", err)
	}
}
