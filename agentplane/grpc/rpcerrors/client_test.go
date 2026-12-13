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
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

func TestClientDeadlinesNameTheUnaryAndStreamingRPC(t *testing.T) {
	server := grpc.NewServer()
	grpcserver.RegisterHealthProbe(server, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	conn := grpcserver.ConnectInMemory(t, server, UnaryOption(), StreamOption())
	for _, rpc := range grpcserver.HealthCalls(healthpb.NewHealthClient(conn)) {
		t.Run(rpc.Method, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			err := rpc.Call(ctx)
			if status.Code(err) != codes.DeadlineExceeded || !strings.Contains(err.Error(), rpc.Method) {
				t.Fatalf("error = %v, want DeadlineExceeded naming %s", err, rpc.Method)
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
