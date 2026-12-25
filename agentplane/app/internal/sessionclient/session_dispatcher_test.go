package sessionclient

import (
	"context"
	"os"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type dispatcherTestServer struct {
	dispatcherpb.UnimplementedSessionDispatcherServer
	call func(context.Context, string) error
}

func (s dispatcherTestServer) CreateSession(ctx context.Context, request *dispatcherpb.CreateSessionRequest) (*dispatcherpb.CreateSessionResponse, error) {
	if err := s.call(ctx, request.GetSessionId()); err != nil {
		return nil, err
	}
	return &dispatcherpb.CreateSessionResponse{Session: &dispatcherpb.Session{
		SessionId: request.GetSessionId(), Placement: request.GetSpec().GetPlacement(),
	}}, nil
}

func (s dispatcherTestServer) GetSession(ctx context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	if err := s.call(ctx, request.GetSessionId()); err != nil {
		return nil, err
	}
	return &dispatcherpb.GetSessionResponse{Session: &dispatcherpb.Session{SessionId: request.GetSessionId()}}, nil
}

func dispatcherClient(t *testing.T, config SessionDispatcherConfig, call func(context.Context, string) error, options ...grpc.ServerOption) *SessionDispatcherClient {
	t.Helper()
	server := grpc.NewServer(options...)
	dispatcherpb.RegisterSessionDispatcherServer(server, dispatcherTestServer{call: call})
	config.Target = grpcserver.Serve(t, server)
	client, err := NewSessionDispatcherClient(config)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// svidDispatcherClient serves the test dispatcher with the Session Dispatcher SVID, requiring the app SVID.
func svidDispatcherClient(t *testing.T, timeout time.Duration, call func(context.Context, string) error) (*SessionDispatcherClient, SessionDispatcherConfig) {
	t.Helper()
	ca := peertlstesting.NewCA(t)
	credentials, err := ca.Issue(t, peertls.SessionDispatcherURI).ServerCredentials(peertls.AppURI)
	if err != nil {
		t.Fatal(err)
	}
	config := SessionDispatcherConfig{TLS: ca.IssueClientTLS(t, peertls.AppURI, peertls.SessionDispatcherURI), Timeout: timeout}
	return dispatcherClient(t, config, call, grpc.Creds(credentials)), config
}

func TestSessionDispatcherClientCredentialsAndRefusals(t *testing.T) {
	refusal, err := status.New(codes.FailedPrecondition, "Session is not confirmed").
		WithDetails(&errdetails.ErrorInfo{Reason: "TEST_REFUSAL_REASON"})
	if err != nil {
		t.Fatal(err)
	}
	refusedID := uuid.NewString()
	seen := make(chan []string, 1)
	client, config := svidDispatcherClient(t, time.Second, func(ctx context.Context, id string) error {
		select {
		case seen <- metadata.ValueFromIncomingContext(ctx, "authorization"):
		default:
			t.Errorf("unexpected extra call for session %q", id)
		}
		if id == refusedID {
			return refusal.Err()
		}
		return nil
	})

	id := uuid.NewString()
	createAndRead(t, client, id, seen)

	checkRefusal := func(method string, err error) {
		t.Helper()
		got, want := status.Convert(err).Proto(), refusal.Proto()
		if got.GetCode() != want.GetCode() || len(got.GetDetails()) != 1 || !proto.Equal(got.GetDetails()[0], want.GetDetails()[0]) {
			t.Errorf("%s error = %v, want %v with details", method, err, refusal)
		}
		checkNoAuthorization(t, seen)
	}
	_, err = client.CreateSession(t.Context(), sessionClientTestRequest(refusedID))
	checkRefusal("CreateSession", err)
	_, err = client.GetSession(t.Context(), &dispatcherpb.GetSessionRequest{SessionId: refusedID})
	checkRefusal("GetSession", err)

	// Subsequent RPCs on this client must fail before dispatch if its credential disappears.
	if err := os.Remove(config.TLS.CertFile); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CreateSession(t.Context(), sessionClientTestRequest(id)); err == nil {
		t.Error("CreateSession succeeded without the configured credential")
	}
	if _, err := client.GetSession(t.Context(), &dispatcherpb.GetSessionRequest{SessionId: id}); err == nil {
		t.Error("GetSession succeeded without the configured credential")
	}
	if len(seen) != 0 {
		t.Error("a call without its configured credential reached the dispatcher")
	}
}

func createAndRead(t *testing.T, client *SessionDispatcherClient, id string, seen <-chan []string) {
	t.Helper()
	request := sessionClientTestRequest(id)
	created, err := client.CreateSession(t.Context(), request)
	if err != nil || created.GetSession().GetSessionId() != id || !proto.Equal(created.GetSession().GetPlacement(), request.GetSpec().GetPlacement()) {
		t.Fatalf("CreateSession = %v, %v", created, err)
	}
	checkNoAuthorization(t, seen)
	read, err := client.GetSession(t.Context(), &dispatcherpb.GetSessionRequest{SessionId: id})
	if err != nil || read.GetSession().GetSessionId() != id {
		t.Fatalf("GetSession = %v, %v", read, err)
	}
	checkNoAuthorization(t, seen)
}

// checkNoAuthorization requires that a call reached the dispatcher without bearer metadata.
func checkNoAuthorization(t *testing.T, seen <-chan []string) {
	t.Helper()
	select {
	case got := <-seen:
		if len(got) != 0 {
			t.Error("unexpected dispatcher authorization metadata")
		}
	default:
		t.Fatal("call did not reach the dispatcher")
	}
}

func TestSessionDispatcherClientMapsDeadline(t *testing.T) {
	client, _ := svidDispatcherClient(t, 50*time.Millisecond, func(ctx context.Context, _ string) error {
		if _, ok := ctx.Deadline(); !ok {
			return status.Error(codes.FailedPrecondition, "dispatcher call has no deadline")
		}
		<-ctx.Done()
		return status.FromContextError(ctx.Err()).Err()
	})
	_, err := client.CreateSession(t.Context(), sessionClientTestRequest(uuid.NewString()))
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("CreateSession = %v, want DeadlineExceeded", err)
	}
}
