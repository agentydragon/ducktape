package dispatcher

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/util/sets"
)

func TestOnlyTheAppClosesAndReopensAdmission(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 5)
	hub, err := wakeups.Listen(t.Context(), databaseURL, store.MailboxNotifyChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hub.Close() })
	const session = "test-admission-session"
	if _, err := createSession(queueStore, admitted(t), session, "test-admission-environment", sandboxUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	service := &Service{Store: queueStore, Hub: hub, WatchLease: time.Minute, DispatcherServices: sets.New(peertls.AppURI, peertls.NotificationsURI)}
	rule, err := auth.Services([]string{peertls.AppURI, peertls.NotificationsURI})
	if err != nil {
		t.Fatal(err)
	}
	appOnly, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	methods := Methods(rule)
	for method, rule := range AdmissionMethods(appOnly) {
		methods[method] = rule
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServer(server, service)
	}, peertls.AppURI, peertls.NotificationsURI)
	app := dispatcherpb.NewSessionDispatcherClient(grpcmethods.AsCaller(connection, peertls.AppURI))
	notifications := dispatcherpb.NewSessionDispatcherClient(grpcmethods.AsCaller(connection, peertls.NotificationsURI))
	ctx := t.Context()
	event := &dispatcherpb.AppendMailboxEventRequest{SessionId: session, Event: &dispatcherpb.MailboxEvent{Provider: "github", SourceEventKey: "delivery-1", Payload: []byte("p")}}

	if _, err := notifications.CloseSession(ctx, &dispatcherpb.CloseSessionRequest{SessionId: session}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("another service closes admission: %v", err)
	}
	if _, err := notifications.ReopenSession(ctx, &dispatcherpb.ReopenSessionRequest{SessionId: session}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("another service reopens admission: %v", err)
	}
	closed, err := app.CloseSession(ctx, &dispatcherpb.CloseSessionRequest{SessionId: session})
	if err != nil || closed.GetSession().GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED {
		t.Fatalf("close: %v %v", closed, err)
	}
	if got, err := notifications.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: session}); err != nil || got.GetSession().GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED {
		t.Fatalf("get closed Session: %v %v", got, err)
	}
	if _, err := notifications.AppendMailboxEvent(ctx, event); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("append to a closed Session: %v", err)
	}
	if _, err := app.AcknowledgeMailbox(ctx, &dispatcherpb.AcknowledgeMailboxRequest{SessionId: session, ThroughCursor: 0}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("acknowledge on a closed Session: %v", err)
	}
	if _, err := app.ReadMailbox(ctx, &dispatcherpb.ReadMailboxRequest{SessionId: session}); err != nil {
		t.Fatalf("read of a closed mailbox: %v", err)
	}
	reopened, err := app.ReopenSession(ctx, &dispatcherpb.ReopenSessionRequest{SessionId: session})
	if err != nil || reopened.GetSession().GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_OPEN {
		t.Fatalf("reopen: %v %v", reopened, err)
	}
	if _, err := notifications.AppendMailboxEvent(ctx, event); err != nil {
		t.Fatalf("append after reopen: %v", err)
	}
	if _, err := app.CloseSession(ctx, &dispatcherpb.CloseSessionRequest{SessionId: "test-no-such-session"}); status.Code(err) != codes.NotFound {
		t.Fatalf("close of a missing Session: %v", err)
	}
	if _, err := app.CloseSession(ctx, &dispatcherpb.CloseSessionRequest{SessionId: session}); err != nil {
		t.Fatal(err)
	}
	if err := queueStore.EndSandbox(ctx, sandboxUID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ReopenSession(ctx, &dispatcherpb.ReopenSessionRequest{SessionId: session}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("reopen after required Environment deletion: %v", err)
	}
}

type recordingDelivery struct {
	mu       sync.Mutex
	commands []*commandpb.Command
	err      error
}

func (d *recordingDelivery) Deliver(_ context.Context, _ SandboxSnapshot, _ string, command *commandpb.Command) (*eventlogpb.EventEntry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.commands = append(d.commands, command)
	return nil, d.err
}

func (d *recordingDelivery) CreateSession(context.Context, SandboxSnapshot, string, *sessionpb.SessionSpec, *string, store.SessionExecution) error {
	return nil
}

type gatedIdentityCatalog struct {
	testCatalog
	lookups        int
	entered        chan struct{}
	continueLookup chan struct{}
}

func (c *gatedIdentityCatalog) GetExecutionIdentity(ctx context.Context, sandbox SandboxSnapshot) (*identitypb.Identity, bool, error) {
	c.lookups++
	if c.lookups == 2 {
		close(c.entered)
		select {
		case <-c.continueLookup:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	return c.testCatalog.GetExecutionIdentity(ctx, sandbox)
}

func TestCloseDuringFinalIdentityLookupHoldsMaterializationUntilReopen(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const sessionID = "closing-materialization-session"
	queueStore := testStore(t, 3)
	sandbox := SandboxSnapshot{Name: "sandbox-materialization", UID: sandboxUID}
	if _, err := createSession(queueStore, ctx, sessionID, sandbox.Name, sandbox.UID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	catalog := &gatedIdentityCatalog{
		testCatalog: testCatalog{sandbox: sandbox}, entered: make(chan struct{}), continueLookup: make(chan struct{}),
	}
	host := &placingRuntime{placed: make(chan store.SessionExecution, 2)}
	worker := &DeliveryWorker{Store: queueStore, Catalog: catalog, Delivery: host}
	worker.init()
	defer worker.queue.ShutDown()
	result := make(chan error, 1)
	go func() { result <- worker.processSession(ctx, sessionID) }()
	select {
	case <-catalog.entered:
	case err := <-result:
		t.Fatalf("delivery exited before the final Identity lookup: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := queueStore.CloseSession(ctx, sessionID, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	close(catalog.continueLookup)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if row, err := queueStore.GetSession(ctx, sessionID); err != nil || row.State != store.SessionWaitingState {
		t.Fatalf("held materialization: %+v, %v", row, err)
	}
	if len(host.placed) != 0 {
		t.Fatal("closed Session reached the host")
	}
	if _, err := queueStore.ReopenSession(ctx, sessionID, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if err := worker.processSession(ctx, sessionID); err != nil {
		t.Fatal(err)
	}
	if row, err := queueStore.GetSession(ctx, sessionID); err != nil || row.State != store.SessionAcceptedState || len(host.placed) != 1 {
		t.Fatalf("resumed materialization: %+v, %v, host calls=%d", row, err, len(host.placed))
	}
}

func TestClosedSessionTurnIsInterruptedOnceSandboxIsReady(t *testing.T) {
	const sessionID = "closed-turn-session"
	activity, err := store.Wire(&dispatcherpb.SessionActivity{
		RecordedAt: timestamppb.Now(),
		Kind: &dispatcherpb.SessionActivity_Observed{Observed: &harnesshostpb.Session{
			SessionId: sessionID, ActiveTurnId: "turn-7",
			Host: &harnesshostpb.Session_EnvironmentHosted{EnvironmentHosted: &harnesshostpb.EnvironmentHostedSession{}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	session := &store.Session{SessionID: sessionID, Placement: placement.EnvironmentHosted, Activity: activity, ActivityLive: true}
	for _, test := range []struct {
		name    string
		session *store.Session
		sandbox SandboxSnapshot
		deliver error
		want    []string
	}{
		{"running turn", session, SandboxSnapshot{}, nil, []string{"turn-7"}},
		{"Sandbox not ready, no wake", session, SandboxSnapshot{Blocker: "suspended"}, nil, nil},
		{"no activity", &store.Session{SessionID: sessionID, Placement: placement.EnvironmentHosted}, SandboxSnapshot{}, nil, nil},
		{"delivery fails and retries", session, SandboxSnapshot{}, errors.New("runner down"), []string{"turn-7"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			delivery := &recordingDelivery{err: test.deliver}
			worker := &DeliveryWorker{Delivery: delivery, Logger: slog.Default()}
			worker.init()
			if err := worker.abortClosedTurn(t.Context(), test.session, test.sandbox); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, command := range delivery.commands {
				got = append(got, command.GetInterruptTurn().GetTurnId())
			}
			if len(got) != len(test.want) || (len(got) == 1 && got[0] != test.want[0]) {
				t.Fatalf("interrupted turns %v, want %v", got, test.want)
			}
			if len(got) == 1 && delivery.commands[0].GetCommandId() != "close-abort:"+sessionID+":turn-7" {
				t.Fatalf("command ID %q does not name the Session and turn", delivery.commands[0].GetCommandId())
			}
		})
	}
}
