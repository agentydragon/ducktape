package bearer

import (
	"context"
	"os"
	"path/filepath"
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

func start(t *testing.T, tokenPath string, timeout time.Duration, probe func(context.Context) error) healthpb.HealthClient {
	t.Helper()
	server := grpc.NewServer()
	grpcserver.RegisterHealthProbe(server, probe)
	connection, err := Dial(grpcserver.Serve(t, server), tokenPath, timeout, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close() })
	return healthpb.NewHealthClient(connection)
}

func writeToken(t *testing.T, path, token string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestEachCallCarriesTheTokenFileAsItIsThen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	seen := make(chan []string, 1)
	client := start(t, path, time.Minute, func(ctx context.Context) error {
		select {
		case seen <- metadata.ValueFromIncomingContext(ctx, "authorization"):
		default:
			t.Error("unexpected additional call")
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, token := range []string{"test-token-one", "test-token-two"} {
		writeToken(t, path, token+"\n")
		for _, rpc := range grpcserver.HealthCalls(client) {
			if err := rpc.Call(ctx); err != nil {
				t.Fatalf("%s: %v", rpc.Method, err)
			}
			select {
			case got := <-seen:
				if len(got) != 1 || got[0] != "Bearer "+token {
					t.Errorf("%s did not send exactly the current token", rpc.Method)
				}
			default:
				t.Fatalf("%s never reached the server", rpc.Method)
			}
		}
	}
}

func TestAnUnreadableTokenFailsTheCallAsUnavailableBeforeItIsSent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	client := start(t, path, time.Minute, func(context.Context) error {
		t.Error("a call without a token reached the server")
		return nil
	})
	for _, name := range []string{"missing", "empty"} {
		t.Run(name, func(t *testing.T) {
			if name == "empty" {
				writeToken(t, path, " \n")
			}
			for _, rpc := range grpcserver.HealthCalls(client) {
				if err := rpc.Call(t.Context()); status.Code(err) != codes.Unavailable || !IsTokenFileError(err) {
					t.Errorf("%s returned %v, want local token-file failure with Unavailable", rpc.Method, err)
				}
			}
		})
	}
}

func TestRemoteUnavailableCannotBeMistakenForATokenFileError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	writeToken(t, path, "test-token")
	client := start(t, path, time.Minute, func(context.Context) error {
		return status.Error(codes.Unavailable, tokenFileEmptyError)
	})
	for _, rpc := range grpcserver.HealthCalls(client) {
		err := rpc.Call(t.Context())
		got := status.Convert(err)
		if got.Code() != codes.Unavailable || got.Message() != tokenFileEmptyError || IsTokenFileError(err) {
			t.Errorf("%s returned %v, want remote Unavailable even with the same message as a local failure", rpc.Method, err)
		}
	}
}

func TestACallEndsWithDeadlineExceededOnceItsTimeoutPasses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	writeToken(t, path, "test-token")
	client := start(t, path, 50*time.Millisecond, func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			return status.Error(codes.FailedPrecondition, "unary call arrived without a deadline")
		}
		<-ctx.Done()
		return ctx.Err()
	})
	_, err := client.Check(t.Context(), &healthpb.HealthCheckRequest{})
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("code %v, want DeadlineExceeded: %v", status.Code(err), err)
	}
}

func TestDialRefusesWhatEveryCallNeeds(t *testing.T) {
	for name, dial := range map[string]func() error{
		"no target":  func() error { _, err := Dial("", "/token", time.Second, nil); return err },
		"no token":   func() error { _, err := Dial("test-host:1", "", time.Second, nil); return err },
		"no timeout": func() error { _, err := Dial("test-host:1", "/token", 0, nil); return err },
	} {
		if dial() == nil {
			t.Errorf("%s: dialing succeeded", name)
		}
	}
}

func TestServiceSVIDCallsHaveNoBearerForUnaryAndStream(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	credentials, err := ca.Issue(t, peertls.HistoryIngressURI).ServerCredentials(peertls.AppURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(credentials))
	grpcserver.RegisterHealthProbe(server, func(ctx context.Context) error {
		if len(metadata.ValueFromIncomingContext(ctx, "authorization")) != 0 {
			t.Error("SVID call sent authorization metadata")
		}
		return nil
	})
	serverAddr := grpcserver.Serve(t, server)
	transport := ca.IssueClientTLS(t, peertls.AppURI, peertls.HistoryIngressURI)
	conn, err := Dial(serverAddr, "", time.Second, transport)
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
	if _, err := Dial(serverAddr, "/unused-token", time.Second, transport); err == nil {
		t.Fatal("accepted configured bearer plus SVID")
	}
}

func TestCallerInterceptorsKeepCredentialsAndUnaryTimeout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	writeToken(t, path, "test-token")
	server := grpc.NewServer()
	grpcserver.RegisterHealthProbe(server, func(ctx context.Context) error {
		method, _ := grpc.Method(ctx)
		if got := metadata.ValueFromIncomingContext(ctx, "authorization"); len(got) != 1 || got[0] != "Bearer test-token" {
			t.Errorf("%s lost the bearer", method)
		}
		if got := metadata.ValueFromIncomingContext(ctx, "test-method"); len(got) != 1 || got[0] != method {
			t.Errorf("%s lost the caller's metadata", method)
		}
		if _, bounded := ctx.Deadline(); bounded != (method == healthpb.Health_Check_FullMethodName) {
			t.Errorf("%s has deadline = %v, only the unary call should be bounded", method, bounded)
		}
		return nil
	})
	conn, err := Dial(grpcserver.Serve(t, server), path, time.Second, nil,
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
