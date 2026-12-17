package svidclient

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// serve starts a History ingress health server that admits the app SVID and returns the app's client transport.
func serve(t *testing.T, probe func(context.Context) error) (string, *peertls.ClientTLS) {
	t.Helper()
	ca := peertlstesting.NewCA(t)
	credentials, err := ca.Issue(t, peertls.HistoryIngressURI).ServerCredentials(peertls.AppURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(credentials))
	grpcserver.RegisterHealthProbe(server, probe)
	return grpcserver.Serve(t, server), ca.IssueClientTLS(t, peertls.AppURI, peertls.HistoryIngressURI)
}

func TestACallEndsWithDeadlineExceededOnceItsTimeoutPasses(t *testing.T) {
	address, transport := serve(t, func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			return status.Error(codes.FailedPrecondition, "unary call arrived without a deadline")
		}
		<-ctx.Done()
		return ctx.Err()
	})
	connection, err := Dial(address, 50*time.Millisecond, transport)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	_, err = healthpb.NewHealthClient(connection).Check(t.Context(), &healthpb.HealthCheckRequest{})
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("code %v, want DeadlineExceeded: %v", status.Code(err), err)
	}
}

func TestDialRefusesWhatEveryCallNeeds(t *testing.T) {
	transport := peertlstesting.NewCA(t).IssueClientTLS(t, peertls.AppURI, peertls.HistoryIngressURI)
	serverOnly := &peertls.ClientTLS{CAFile: transport.CAFile, ServerURI: transport.ServerURI}
	for name, dial := range map[string]func() error{
		"no target":      func() error { _, err := Dial("", time.Second, transport); return err },
		"no timeout":     func() error { _, err := Dial("test-host:1", 0, transport); return err },
		"no transport":   func() error { _, err := Dial("test-host:1", time.Second, nil); return err },
		"no caller SVID": func() error { _, err := Dial("test-host:1", time.Second, serverOnly); return err },
	} {
		if dial() == nil {
			t.Errorf("%s: dialing succeeded", name)
		}
	}
}

func TestServiceSVIDCallsHaveNoBearerForUnaryAndStream(t *testing.T) {
	address, transport := serve(t, func(ctx context.Context) error {
		if len(metadata.ValueFromIncomingContext(ctx, "authorization")) != 0 {
			t.Error("SVID call sent authorization metadata")
		}
		return nil
	})
	conn, err := Dial(address, time.Second, transport)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	mixed := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer forbidden")
	for _, rpc := range grpcserver.HealthCalls(healthpb.NewHealthClient(conn)) {
		if err := rpc.Call(ctx); err != nil {
			t.Fatalf("%s: %v", rpc.Method, err)
		}
		if err := rpc.Call(mixed); status.Code(err) != codes.Unauthenticated {
			t.Errorf("%s with mixed outgoing auth = %v", rpc.Method, err)
		}
	}
}

func TestCallerInterceptorsKeepUnaryTimeout(t *testing.T) {
	address, transport := serve(t, func(ctx context.Context) error {
		method, _ := grpc.Method(ctx)
		if got := metadata.ValueFromIncomingContext(ctx, "test-method"); len(got) != 1 || got[0] != method {
			t.Errorf("%s lost the caller's metadata", method)
		}
		if _, bounded := ctx.Deadline(); bounded != (method == healthpb.Health_Check_FullMethodName) {
			t.Errorf("%s has deadline = %v, only the unary call should be bounded", method, bounded)
		}
		return nil
	})
	conn, err := Dial(address, time.Second, transport,
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			return invoke(metadata.AppendToOutgoingContext(ctx, "test-method", method), method, req, reply, cc, opts...)
		}),
		grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, start grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			return start(metadata.AppendToOutgoingContext(ctx, "test-method", method), desc, cc, method, opts...)
		}))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, rpc := range grpcserver.HealthCalls(healthpb.NewHealthClient(conn)) {
		if err := rpc.Call(t.Context()); err != nil {
			t.Fatalf("%s: %v", rpc.Method, err)
		}
	}
}
