package dispatcher

import (
	"context"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"google.golang.org/grpc"
	"k8s.io/apimachinery/pkg/util/sets"
)

func appDispatcherClient(t *testing.T, service *Service) dispatcherpb.SessionDispatcherServiceClient {
	t.Helper()
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, Methods(rule), func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	}, peertls.AppURI)
	return dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(connection, peertls.AppURI))
}

func TestSessionWatchAsApp(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 5)
	hub := testwakeups.NewHub(t, databaseURL, store.SessionNotifyChannel)
	if _, err := createSession(queueStore, admitted(t), "test-app-unrecorded-session", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	service := &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queueStore, Hub: hub, WatchLease: time.Minute, DispatcherServices: sets.New(peertls.AppURI)}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := appDispatcherClient(t, service).WatchSessions(ctx, &dispatcherpb.WatchSessionsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	read := func() *dispatcherpb.WatchSessionsResponse {
		t.Helper()
		frame, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		if frame.GetResumeToken() == "" {
			t.Fatal("missing stream checkpoint")
		}
		return frame
	}
	first := read()
	if first.GetSession().GetSessionId() != "test-app-unrecorded-session" || first.GetSession().GetStatus().GetMaterialization() != dispatcherpb.SessionStatus_MATERIALIZATION_WAITING {
		t.Fatalf("first session frame = %v", first)
	}
	if frame := read(); frame.GetCaughtUp() == nil {
		t.Fatalf("expected CaughtUp, got %v", frame)
	}
}
