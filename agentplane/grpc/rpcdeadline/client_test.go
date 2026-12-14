package rpcdeadline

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
	conn := grpcserver.ConnectInMemory(t, server, LabelOptions()...)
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

func TestLabelPreservesOtherErrorsAndContext(t *testing.T) {
	for _, err := range []error{nil, io.EOF, context.Canceled, status.Error(codes.NotFound, "missing")} {
		if got := Label("/service/method", err); got != err {
			t.Errorf("got %v, want unchanged %v", got, err)
		}
	}
	if err := Label("/service/method", context.DeadlineExceeded); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wrapped deadline does not retain cause: %v", err)
	}
}

func TestUnaryTimeoutCancelsInvocation(t *testing.T) {
	// The deadline may expire before a network RPC reaches its servicer. Observe
	// cancellation at the invoker boundary without depending on transport startup.
	invoke := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		<-ctx.Done()
		return status.FromContextError(ctx.Err()).Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := UnaryTimeout(50*time.Millisecond)(ctx, healthpb.Health_Check_FullMethodName, nil, nil, nil, invoke)
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("invocation error = %v, want DeadlineExceeded", err)
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("unary timeout canceled the parent context: %v", err)
	}
}

func TestUnaryTimeoutHonorsCallerDeadlineAndReleasesContextOnReturn(t *testing.T) {
	caller, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	want, _ := caller.Deadline()
	var invoked context.Context
	invoke := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		invoked = ctx
		return nil
	}
	if err := UnaryTimeout(time.Hour)(caller, healthpb.Health_Check_FullMethodName, nil, nil, nil, invoke); err != nil {
		t.Fatal(err)
	}
	if got, ok := invoked.Deadline(); !ok || !got.Equal(want) {
		t.Errorf("invocation deadline = %v, want caller deadline %v", got, want)
	}
	if invoked.Err() != context.Canceled || caller.Err() != nil {
		t.Errorf("after return: invocation error = %v, caller error = %v", invoked.Err(), caller.Err())
	}
}
