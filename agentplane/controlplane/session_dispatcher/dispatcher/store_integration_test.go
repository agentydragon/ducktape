package dispatcher

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/util/workqueue"
)

const environmentUID = "00000000-0000-4000-8000-000000000001"

// caller supplies the legacy account provenance and namespace used by retained-row fixtures.
var caller = auth.Account{Namespace: "test-callers", Name: "test-app"}

type admissionContextCapture struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
	captured chan context.Context
	release  chan struct{}
}

func (s admissionContextCapture) GetDispatch(ctx context.Context, _ *dispatcherpb.GetDispatchRequest) (*dispatcherpb.GetDispatchResponse, error) {
	s.captured <- ctx
	<-s.release
	return nil, status.Error(codes.Canceled, "fixture complete")
}

// admitted returns a live context captured behind the real shared gRPC admission middleware.
// The fixture holds its RPC open so the context remains valid for direct handler/store tests.
func admitted(t *testing.T) context.Context {
	t.Helper()
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	return captureAdmission(t, rule, peertls.AppURI)
}

func captureAdmission(t *testing.T, rule auth.Rule, uri string) context.Context {
	t.Helper()
	ca := transporttesting.NewCA(t)
	serverTLS, err := ca.Issue(t, peertls.SessionDispatcherURI).WorkloadServerTLSConfigWithServices(peertls.SessionDispatcherURI, true)
	if err != nil {
		t.Fatal(err)
	}
	clientTLS, err := ca.Issue(t, uri).ClientTLSConfig(peertls.SessionDispatcherURI)
	if err != nil {
		t.Fatal(err)
	}
	methods := auth.Methods{dispatcherpb.SessionDispatcherService_GetDispatch_FullMethodName: rule}
	listener := listenertest.Loopback(t)
	service := admissionContextCapture{captured: make(chan context.Context, 1), release: make(chan struct{})}
	server := grpc.NewServer(append(methods.ServerOptions(0), grpc.Creds(credentials.NewTLS(serverTLS)))...)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	go func() { _ = server.Serve(listener) }()
	connection, err := grpc.NewClient(listener.Addr().String(), grpc.WithNoProxy(), grpc.WithTransportCredentials(credentials.NewTLS(clientTLS)))
	if err != nil {
		server.Stop()
		t.Fatal(err)
	}
	callContext, cancel := context.WithCancel(context.Background())
	go func() {
		_, _ = dispatcherpb.NewSessionDispatcherServiceClient(connection).GetDispatch(callContext, &dispatcherpb.GetDispatchRequest{})
	}()
	var captured context.Context
	select {
	case captured = <-service.captured:
	case <-time.After(5 * time.Second):
		cancel()
		server.Stop()
		connection.Close()
		t.Fatal("shared auth middleware did not admit the fixture call")
	}
	t.Cleanup(func() {
		cancel()
		close(service.release)
		server.Stop()
		_ = connection.Close()
	})
	return captured
}

// oneEnvironment is an inventory of the single Environment "environment-api", with the given delivery blocker.
type oneEnvironment struct{ blocker string }

func (oneEnvironment) GetExecutionIdentity(context.Context, EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	return testExecutionIdentity(), true, nil
}

func (s oneEnvironment) GetEnvironmentSnapshot(_ context.Context, uid string) (EnvironmentSnapshot, bool, error) {
	if uid != environmentUID {
		return EnvironmentSnapshot{}, false, nil
	}
	return EnvironmentSnapshot{Name: "environment-api", UID: uid, Blocker: s.blocker}, true, nil
}

type rejectingRuntime struct {
	command *commandpb.Command
	err     error
}

func (r *rejectingRuntime) Deliver(_ context.Context, _ EnvironmentSnapshot, _ string, command *commandpb.Command) (*eventlogpb.EventEntry, error) {
	r.command = command
	return nil, r.err
}

func (r *rejectingRuntime) CreateSession(context.Context, EnvironmentSnapshot, string, *sessionpb.SessionSpec, *string, store.SessionExecution) error {
	return r.err
}

func testStore(t *testing.T, cap int) *store.Store {
	t.Helper()
	queueStore, _ := testStoreWithURL(t, cap)
	return queueStore
}

func testStoreWithURL(t *testing.T, cap int) (*store.Store, string) {
	t.Helper()
	databaseURL := integrationDatabase.Clone(t)
	db := postgres.Open(t, databaseURL)
	return store.NewIsolatedStoreForTest(db, cap), databaseURL
}

func claimSessionOwner(t *testing.T, queueStore *store.Store, sessionID string) store.SessionOwner {
	t.Helper()
	owner, err := queueStore.AcquireSessionLease(t.Context(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := queueStore.ReleaseSessionLease(context.Background(), *owner); err != nil {
			t.Error(err)
		}
	})
	return *owner
}

func input(id, value string) *commandpb.Command {
	return &commandpb.Command{CommandId: id, Operation: &commandpb.Command_SubmitInput{
		SubmitInput: &commandpb.SubmitInput{Text: value},
	}}
}

// enqueueWithSession seeds an already materialized Session for tests of command delivery.
func enqueueWithSession(t *testing.T, queueStore *store.Store, ctx context.Context, sessionID, environmentUID string, command *commandpb.Command) (*store.Dispatch, error) {
	t.Helper()
	if _, err := queueStore.GetSession(ctx, sessionID); errors.Is(err, store.ErrNotFound) {
		if _, err := createSession(queueStore, ctx, sessionID, environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
			return nil, err
		}
		if _, err := queueStore.DB.ExecContext(ctx, "UPDATE session_record SET state_value=$2 WHERE session_id=$1", sessionID, store.SessionAcceptedState); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return queueStore.Enqueue(ctx, sessionID, environmentUID, command, testStoreCaller())
}

func TestDeletedEnvironmentRetainsSessionsAndSettlesUnfinishedMaterialization(t *testing.T) {
	ctx := t.Context()
	queueStore := testStore(t, 3)
	uid := uuid.NewString()
	states := []struct {
		before, after dispatcherpb.SessionStatus_Materialization
	}{
		{store.SessionWaitingState, store.SessionFailedState},
		{store.SessionInProgressState, store.SessionUnknownState},
		{store.SessionAcceptedState, store.SessionAcceptedState},
		{store.SessionFailedState, store.SessionFailedState},
		{store.SessionUnknownState, store.SessionUnknownState},
	}
	ids := make([]string, len(states))
	for i, state := range states {
		ids[i] = uuid.NewString()
		if _, err := createSession(queueStore, ctx, ids[i], uid, &sessionpb.SessionSpec{}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := queueStore.DB.ExecContext(ctx, "UPDATE session_record SET state_value=$2,reason='prior evidence' WHERE session_id=$1", ids[i], state.before); err != nil {
			t.Fatal(err)
		}
	}
	if err := queueStore.EndEnvironment(ctx, uid); err != nil {
		t.Fatal(err)
	}
	if uids, err := queueStore.ListEnvironmentUIDs(ctx); err != nil || len(uids) != 0 {
		t.Fatalf("retained Sessions re-entered cleanup inventory: %+v %v", uids, err)
	}
	for i, state := range states {
		row, err := queueStore.GetSession(ctx, ids[i])
		if err != nil || row.EnvironmentDeletedAt == nil || row.EnvironmentUID != uid || row.State != state.after {
			t.Fatalf("retained Session %d: %+v %v", i, row, err)
		}
		if state.before == store.SessionWaitingState || state.before == store.SessionInProgressState {
			if row.Reason != "environment_deleted" {
				t.Fatalf("unfinished Session reason %d = %q", i, row.Reason)
			}
		} else if row.Reason != "prior evidence" {
			t.Fatalf("terminal Session evidence %d changed: %q", i, row.Reason)
		}
		projection, err := DescribeSession(row)
		if err != nil || !projection.GetStatus().GetDetached() || projection.GetPlacementGeneration() != 1 ||
			projection.GetPlacement().GetEnvironmentHosted().GetEnvironmentUid() != uid ||
			projection.GetStatus().GetRequiredEnvironment() != dispatcherpb.SessionStatus_REQUIRED_ENVIRONMENT_DELETED {
			t.Fatalf("retained Session availability %d: %+v %v", i, projection, err)
		}
		if err := queueStore.EndEnvironment(ctx, uid); err != nil {
			t.Fatal(err)
		}
		after, err := queueStore.GetSession(ctx, ids[i])
		if err != nil || !after.UpdatedAt.Equal(row.UpdatedAt) || !after.EnvironmentDeletedAt.Equal(*row.EnvironmentDeletedAt) {
			t.Fatalf("repeated cleanup rewrote Session %d: %+v %v", i, after, err)
		}
	}
}

func TestRPCAdmissionReturnsSameQueuedReceiptAndConflicts(t *testing.T) {
	queueStore := testStore(t, 3)
	service := &Service{
		Store: queueStore, DispatcherServices: sets.New(peertls.AppURI), Environments: oneEnvironment{}, IdentityNames: identityNames(testExecutionIdentity()),
	}
	ctx := admitted(t)
	if _, err := createSession(queueStore, ctx, "api-session", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	request := &dispatcherpb.SubmitInputRequest{CommandId: "api-a", SessionId: "api-session", Text: "hello"}
	first, err := service.SubmitInput(ctx, request)
	if err != nil || first.GetDispatch().GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER || first.GetDispatch().GetEnvironmentUid() != environmentUID {
		t.Fatalf("first receipt: %+v %v", first, err)
	}
	again, err := service.SubmitInput(ctx, request)
	if err != nil || again.GetDispatch().GetCreatedAt().AsTime() != first.GetDispatch().GetCreatedAt().AsTime() {
		t.Fatalf("retry: %+v %v", again, err)
	}
	_, err = service.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{CommandId: "api-a", SessionId: "api-session", Text: "different"})
	if status.Code(err) != codes.AlreadyExists {
		t.Fatalf("conflict status: %v", err)
	}
	_, err = service.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{CommandId: "api-b", SessionId: "missing"})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("missing Environment status: %v", err)
	}
}

type collectedWatch struct {
	grpc.ServerStream
	ctx    context.Context
	frames []*dispatcherpb.WatchDispatchesResponse
}

func (w *collectedWatch) Context() context.Context { return w.ctx }

func (w *collectedWatch) Send(frame *dispatcherpb.WatchDispatchesResponse) error {
	w.frames = append(w.frames, frame)
	return nil
}

type channelWatch struct {
	grpc.ServerStream
	ctx    context.Context
	frames chan *dispatcherpb.WatchDispatchesResponse
}

func (w *channelWatch) Context() context.Context { return w.ctx }

func (w *channelWatch) Send(frame *dispatcherpb.WatchDispatchesResponse) error {
	select {
	case w.frames <- frame:
		return nil
	case <-w.ctx.Done():
		return w.ctx.Err()
	}
}

type blockedDispatchWatch struct {
	grpc.ServerStream
	ctx          context.Context
	started      chan struct{}
	finished     chan struct{}
	release      <-chan struct{}
	startOnce    sync.Once
	finishedOnce sync.Once
}

func (w *blockedDispatchWatch) Context() context.Context { return w.ctx }

func (w *blockedDispatchWatch) Send(*dispatcherpb.WatchDispatchesResponse) error {
	w.startOnce.Do(func() { close(w.started) })
	<-w.release
	w.finishedOnce.Do(func() { close(w.finished) })
	return nil
}

func TestWatchSendsMatchingDispatchesThenCaughtUp(t *testing.T) {
	ctx := admitted(t)
	queueStore, databaseURL := testStoreWithURL(t, 5)
	for _, id := range []string{"watch-a", "watch-b", "watch-c"} {
		if _, err := enqueueWithSession(t, queueStore, ctx, "watch-session", environmentUID, input(id, "x")); err != nil {
			t.Fatal(err)
		}
	}
	service := &Service{
		Store: queueStore, DispatcherServices: sets.New(peertls.AppURI), Hub: testwakeups.NewHub(t, databaseURL, store.NotifyChannel), IdentityNames: identityNames(testExecutionIdentity()),
		WatchLease: 100 * time.Millisecond,
	}
	watch := &collectedWatch{ctx: ctx}
	err := service.WatchDispatches(&dispatcherpb.WatchDispatchesRequest{Filter: &dispatcherpb.DispatchFilter{
		Scope:      &dispatcherpb.DispatchFilter_SessionId{SessionId: "watch-session"},
		CommandIds: []string{"watch-a", "watch-c", "watch-absent"},
	}}, watch)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, frame := range watch.frames {
		switch frame := frame.GetFrame().(type) {
		case *dispatcherpb.WatchDispatchesResponse_Dispatch:
			got = append(got, frame.Dispatch.GetCommandId())
		case *dispatcherpb.WatchDispatchesResponse_CaughtUp:
			got = append(got, "caught-up")
		}
	}
	if want := []string{"watch-a", "watch-c", "caught-up"}; !slices.Equal(got, want) {
		t.Fatalf("frames %v, want %v", got, want)
	}
}

func TestWatchDispatchesPublishesWakeOnlyReceiptChanges(t *testing.T) {
	base := admitted(t)
	queueStore, databaseURL := testStoreWithURL(t, 3)
	uid := uuid.NewString()
	dispatch, err := enqueueWithSession(t, queueStore, base, "watch-wake-session", uid,
		input("watch-wake-command", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	deliveryOwner := claimSessionOwner(t, queueStore, dispatch.SessionID)
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	watchCtx, cancelWatch := context.WithCancel(base)
	defer cancelWatch()
	service := &Service{
		Store: queueStore, DispatcherServices: sets.New(peertls.AppURI), Hub: hub, WatchLease: time.Minute, IdentityNames: identityNames(testExecutionIdentity()),
	}
	stream := &channelWatch{ctx: watchCtx, frames: make(chan *dispatcherpb.WatchDispatchesResponse, 8)}
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- service.WatchDispatches(&dispatcherpb.WatchDispatchesRequest{Filter: &dispatcherpb.DispatchFilter{
			Scope: &dispatcherpb.DispatchFilter_SessionId{SessionId: dispatch.SessionID},
		}}, stream)
	}()
	receive := func() *dispatcherpb.WatchDispatchesResponse {
		t.Helper()
		select {
		case frame := <-stream.frames:
			return frame
		case err := <-watchDone:
			t.Fatalf("watch stopped before expected frame: %v", err)
			return nil
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for watch frame")
			return nil
		}
	}
	first := receive().GetDispatch()
	if first == nil || first.GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER ||
		first.GetWakeAssessment().GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_NOT_EVALUATED {
		t.Fatalf("initial watch receipt: %+v", first)
	}
	if receive().GetCaughtUp() == nil {
		t.Fatal("watch did not send CaughtUp after initial receipt")
	}
	blocker := &environmentlifecyclepb.DeliveryBlocker{Kind: environmentlifecyclepb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_ENVIRONMENT_SUSPENDED}
	assessment := &environmentlifecyclepb.WakeAssessment{
		State:      environmentlifecyclepb.WakeState_WAKE_STATE_DENIED,
		Reason:     environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED,
		ObservedAt: timestamppb.Now(), TargetGeneration: proto.Int64(11),
	}
	if err := queueStore.SetDeliveryAssessment(base, dispatch.CommandID, deliveryOwner, false, blocker, assessment); err != nil {
		t.Fatal(err)
	}
	updated := receive().GetDispatch()
	if updated == nil || updated.GetState() != first.GetState() || updated.GetReason() != first.GetReason() ||
		!proto.Equal(updated.GetDeliveryBlocker(), blocker) || !proto.Equal(updated.GetWakeAssessment(), assessment) {
		t.Fatalf("wake-only watch update: %+v", updated)
	}
	cancelWatch()
	select {
	case err := <-watchDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("WatchDispatches() = %v, want cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch did not stop after caller cancellation")
	}
}

func TestWatchDispatchesWriteTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	release := make(chan struct{})
	stream := &blockedDispatchWatch{
		ctx: ctx, started: make(chan struct{}), finished: make(chan struct{}), release: release,
	}
	defer close(release)
	service := &Service{WatchWriteTimeout: 25 * time.Millisecond}
	err := service.sendWatchDispatch(ctx, stream, &dispatcherpb.WatchDispatchesResponse{})
	if status.Code(err) != codes.DeadlineExceeded || ctx.Err() != nil {
		t.Fatalf("blocked dispatch write: %v, caller: %v", err, ctx.Err())
	}
}

func TestWatchDispatchesEndsBlockedWriteOnLeaseOrCancellation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cancel  bool
		wantErr bool
	}{
		{name: "lease"},
		{name: "caller cancellation", cancel: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := admitted(t)
			ctx, cancel := context.WithCancel(base)
			defer cancel()
			release := make(chan struct{})
			stream := &blockedDispatchWatch{
				ctx: ctx, started: make(chan struct{}), finished: make(chan struct{}), release: release,
			}
			done := make(chan error, 1)
			leaseCtx, endLease := context.WithCancel(ctx)
			defer endLease()
			if tc.cancel {
				queueStore, databaseURL := testStoreWithURL(t, 5)
				service := &Service{
					Store: queueStore, DispatcherServices: sets.New(peertls.AppURI), Hub: testwakeups.NewHub(t, databaseURL, store.NotifyChannel), IdentityNames: identityNames(testExecutionIdentity()),
					WatchLease: time.Hour,
				}
				request := &dispatcherpb.WatchDispatchesRequest{Filter: &dispatcherpb.DispatchFilter{
					Scope: &dispatcherpb.DispatchFilter_SessionId{SessionId: "blocked-watch-session"},
				}}
				go func() { done <- service.WatchDispatches(request, stream) }()
			} else {
				// End the send's lease after Send starts, independent of how long a
				// PostgreSQL connection or initial snapshot would take to acquire.
				go func() {
					err := (&Service{}).sendWatchDispatch(leaseCtx, stream, &dispatcherpb.WatchDispatchesResponse{
						Frame: &dispatcherpb.WatchDispatchesResponse_CaughtUp{CaughtUp: &dispatcherpb.CaughtUp{}},
					})
					if status.Code(err) != codes.Canceled {
						done <- fmt.Errorf("send did not end at its lease boundary: %v", err)
						return
					}
					done <- watchEnd(ctx, leaseCtx, err)
				}()
			}
			channeltest.ClosedWithin(t, 5*time.Second, stream.started, "WatchDispatches caught-up write")
			if tc.cancel {
				cancel()
			} else {
				endLease()
			}
			select {
			case err := <-done:
				if tc.wantErr {
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("WatchDispatches() = %v, want context.Canceled", err)
					}
				} else if err != nil {
					t.Fatalf("WatchDispatches() = %v, want clean lease renewal", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("lease or caller cancellation did not return the handler")
			}

			close(release)
			channeltest.ClosedWithin(t, 5*time.Second, stream.finished, "blocked Send completion after release")
		})
	}
}

func TestInterruptTurnQueuesAndReconcilesExactTurn(t *testing.T) {
	ctx := admitted(t)
	queueStore := testStore(t, 3)
	service := &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queueStore, DispatcherServices: sets.New(peertls.AppURI), Environments: oneEnvironment{}}
	if _, err := createSession(queueStore, ctx, "api-session", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	request := &dispatcherpb.InterruptTurnRequest{CommandId: "interrupt-stale-turn", SessionId: "api-session", TurnId: "turn-stale"}
	empty := proto.CloneOf(request)
	empty.TurnId = ""
	if _, err := service.InterruptTurn(ctx, empty); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty turn_id status = %v, want InvalidArgument", err)
	}
	first, err := service.InterruptTurn(ctx, request)
	if err != nil || first.GetDispatch().GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER || first.GetDispatch().GetOperation() != commandpb.Operation_OPERATION_INTERRUPT_TURN {
		t.Fatalf("queued interrupt: %v %v", first, err)
	}
	retry, err := service.InterruptTurn(ctx, request)
	if err != nil || !proto.Equal(first, retry) {
		t.Fatalf("interrupt retry: %v %v", retry, err)
	}
	conflict := proto.CloneOf(request)
	conflict.TurnId = "other-turn"
	if _, err := service.InterruptTurn(ctx, conflict); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("conflicting target: %v", err)
	}
	head, err := queueStore.GetDispatch(ctx, request.CommandId)
	if err != nil || head.Command.GetInterruptTurn().GetTurnId() != request.TurnId {
		t.Fatalf("stored exact turn: %+v %v", head, err)
	}
	deliveryOwner := claimSessionOwner(t, queueStore, request.SessionId)
	runtime := &rejectingRuntime{err: status.Error(codes.FailedPrecondition, "turn is no longer current")}
	session, err := queueStore.GetSession(ctx, request.SessionId)
	if err != nil {
		t.Fatal(err)
	}
	worker := &DeliveryWorker{Store: queueStore, Delivery: runtime, Catalog: testCatalog{}}
	worker.init()
	defer worker.queue.ShutDown()
	if !worker.deliverCommand(ctx, head, EnvironmentSnapshot{UID: environmentUID}, deliveryOwner, session) {
		t.Fatal("worker did not attempt interrupt")
	}
	row, err := queueStore.GetDispatch(ctx, request.CommandId)
	if err != nil || row.State != store.FailedState || runtime.command.GetInterruptTurn().GetTurnId() != request.TurnId {
		t.Fatalf("stale interrupt result: %+v %v", row, err)
	}
}

type testCatalog struct{ environment EnvironmentSnapshot }

func (testCatalog) GetExecutionIdentity(context.Context, EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	return testExecutionIdentity(), true, nil
}

func (c testCatalog) GetEnvironmentSnapshot(_ context.Context, uid string) (EnvironmentSnapshot, bool, error) {
	return c.environment, uid == c.environment.UID, nil
}

func (c testCatalog) ListEnvironments(context.Context) ([]EnvironmentSnapshot, error) {
	return []EnvironmentSnapshot{c.environment}, nil
}

func (c testCatalog) CurrentEnvironmentUIDs(context.Context) (map[string]struct{}, error) {
	return map[string]struct{}{c.environment.UID: {}}, nil
}
func (testCatalog) WatchEnvironments(func(EnvironmentKey)) (func(), error) { return func() {}, nil }
func (c testCatalog) EnvironmentExists(_ context.Context, key EnvironmentKey) (bool, error) {
	return c.environment.UID == key.UID, nil
}
func (testCatalog) WaitSynced(context.Context) bool { return true }

type growingCatalog struct{ environments []EnvironmentSnapshot }

func (*growingCatalog) GetExecutionIdentity(context.Context, EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	return testExecutionIdentity(), true, nil
}

func (c *growingCatalog) GetEnvironmentSnapshot(_ context.Context, uid string) (EnvironmentSnapshot, bool, error) {
	for _, environment := range c.environments {
		if environment.UID == uid {
			return environment, true, nil
		}
	}
	return EnvironmentSnapshot{}, false, nil
}

func (c *growingCatalog) ListEnvironments(context.Context) ([]EnvironmentSnapshot, error) {
	return c.environments, nil
}

func (c *growingCatalog) CurrentEnvironmentUIDs(context.Context) (map[string]struct{}, error) {
	result := make(map[string]struct{}, len(c.environments))
	for _, environment := range c.environments {
		result[environment.UID] = struct{}{}
	}
	return result, nil
}

func (*growingCatalog) WatchEnvironments(func(EnvironmentKey)) (func(), error) { return func() {}, nil }

func (c *growingCatalog) EnvironmentExists(_ context.Context, key EnvironmentKey) (bool, error) {
	for _, s := range c.environments {
		if s.UID == key.UID {
			return true, nil
		}
	}
	return false, nil
}
func (*growingCatalog) WaitSynced(context.Context) bool { return true }

type blockedSessionRuntime struct {
	entered chan string
	release chan struct{}
}

func (r *blockedSessionRuntime) Deliver(ctx context.Context, _ EnvironmentSnapshot, sessionID string, _ *commandpb.Command) (*eventlogpb.EventEntry, error) {
	r.entered <- sessionID
	select {
	case <-r.release:
		return &eventlogpb.EventEntry{Cursor: 1}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (*blockedSessionRuntime) CreateSession(context.Context, EnvironmentSnapshot, string, *sessionpb.SessionSpec, *string, store.SessionExecution) error {
	return nil
}

func TestWorkersProcessDifferentSessionsOnSameEnvironmentConcurrently(t *testing.T) {
	ctx := context.Background()
	queueStore := testStore(t, 3)
	const environmentName = "shared-environment"
	const environmentUID = "00000000-0000-4000-8000-000000000084"
	for _, sessionID := range []string{"parallel-session-a", "parallel-session-b"} {
		if _, err := enqueueWithSession(t, queueStore, ctx, sessionID, environmentUID, input(sessionID+"-input", "hello")); err != nil {
			t.Fatal(err)
		}
	}
	runtime := &blockedSessionRuntime{entered: make(chan string, 2), release: make(chan struct{}, 2)}
	environment := EnvironmentSnapshot{Name: environmentName, UID: environmentUID, Incarnation: "pod-1"}
	workers := []*DeliveryWorker{
		{Store: queueStore, Catalog: testCatalog{environment: environment}, Wake: testWake{}, Delivery: runtime},
		{Store: queueStore, Catalog: testCatalog{environment: environment}, Wake: testWake{}, Delivery: runtime},
	}
	for _, worker := range workers {
		worker.init()
		defer worker.queue.ShutDown()
	}
	results := make(chan error, 2)
	go func() { results <- workers[0].processSession(ctx, "parallel-session-a") }()
	select {
	case got := <-runtime.entered:
		if got != "parallel-session-a" {
			t.Fatalf("first delivery session = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first Session did not reach the Runner")
	}
	go func() { results <- workers[1].processSession(ctx, "parallel-session-b") }()
	select {
	case got := <-runtime.entered:
		if got != "parallel-session-b" {
			t.Fatalf("second delivery session = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a held Session lease blocked different work on the same Environment")
	}
	runtime.release <- struct{}{}
	runtime.release <- struct{}{}
	for range 2 {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Session delivery did not finish")
		}
	}
	for _, commandID := range []string{"parallel-session-a-input", "parallel-session-b-input"} {
		row, err := queueStore.GetDispatch(ctx, commandID)
		if err != nil || row.State != store.AdmittedState {
			t.Fatalf("parallel command %s: %+v %v", commandID, row, err)
		}
	}
}

type retryRuntime struct {
	mu        sync.Mutex
	calls     int
	commandID string
}

type recordingDelayQueue struct {
	workqueue.TypedRateLimitingInterface[string]
	delays []time.Duration
	added  []string
}

func (q *recordingDelayQueue) AddAfter(_ string, delay time.Duration) {
	q.delays = append(q.delays, delay)
}

func (q *recordingDelayQueue) Add(item string) {
	q.added = append(q.added, item)
}

func TestWorkerRetainsBackoffAcrossUncertainReplies(t *testing.T) {
	worker := &DeliveryWorker{}
	worker.init()
	defer worker.queue.ShutDown()
	recorded := &recordingDelayQueue{TypedRateLimitingInterface: worker.queue}
	worker.queue = recorded
	for attempt, delay := range []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second} {
		state, reason := worker.deliveryFailure("session", "command", environmentUID, "pod-1",
			status.Error(codes.Unavailable, "uncertain reply"))
		if state != store.QueueState || reason != "runner_unreachable: Unavailable: uncertain reply" {
			t.Fatalf("attempt %d: %s %s", attempt+1, state, reason)
		}
		if got := worker.limiter.NumRequeues("session"); got != attempt+1 {
			t.Fatalf("attempt %d: limiter count %d", attempt+1, got)
		}
		if got := recorded.delays[attempt]; got != delay {
			t.Fatalf("attempt %d: queued delay %s, want %s", attempt+1, got, delay)
		}
	}
	worker.clearRetry("session")
	if got := worker.limiter.NumRequeues("session"); got != 0 {
		t.Fatalf("terminal settlement retained %d attempts", got)
	}
}

type acceptingRuntime struct{ calls chan string }

func (r *acceptingRuntime) Deliver(_ context.Context, _ EnvironmentSnapshot, _ string, command *commandpb.Command) (*eventlogpb.EventEntry, error) {
	r.calls <- command.GetCommandId()
	return &eventlogpb.EventEntry{Cursor: 1}, nil
}

func (r *acceptingRuntime) CreateSession(_ context.Context, _ EnvironmentSnapshot, sessionID string, _ *sessionpb.SessionSpec, _ *string, _ store.SessionExecution) error {
	r.calls <- "opening:" + sessionID
	return nil
}

func TestWorkerNotificationPreservesFailureBackoff(t *testing.T) {
	ctx := context.Background()
	queueStore := testStore(t, 3)
	const uid = "00000000-0000-4000-8000-000000000073"
	const sessionID = "rpc-backoff-session"
	const commandID = "rpc-backoff-command"
	if _, err := enqueueWithSession(t, queueStore, ctx, sessionID, uid, input(commandID, "hello")); err != nil {
		t.Fatal(err)
	}
	runtime := &acceptingRuntime{calls: make(chan string, 1)}
	worker := &DeliveryWorker{Store: queueStore, Catalog: testCatalog{EnvironmentSnapshot{
		Name: "environment-rpc-backoff", UID: uid, Incarnation: "pod-1",
	}}, Wake: testWake{}, Delivery: runtime}
	worker.init()
	defer worker.queue.ShutDown()
	recorded := &recordingDelayQueue{TypedRateLimitingInterface: worker.queue}
	worker.queue = recorded
	worker.setRetry(sessionID, commandID, time.Minute)
	before := len(recorded.delays)
	if err := worker.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if len(recorded.added) != 0 || len(recorded.delays) <= before {
		t.Fatalf("notification failed to preserve delayed RPC retry: immediate %v, delayed %v", recorded.added, recorded.delays)
	}
	for _, delay := range recorded.delays[before:] {
		if delay <= 0 || delay > time.Until(worker.retryFor(sessionID).until)+time.Second {
			t.Fatalf("notification scheduled RPC retry outside due time: %s", delay)
		}
	}
	if err := worker.processSession(ctx, sessionID); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-runtime.calls:
		t.Fatalf("RPC retry called Runner early: %s", got)
	default:
	}
}

func TestWorkerRequiresFreshLeaseBeforeDelivery(t *testing.T) {
	ctx := context.Background()
	queueStore := testStore(t, 3)
	if _, err := enqueueWithSession(t, queueStore, ctx, "fenced-session", environmentUID, input("fenced-input", "hello")); err != nil {
		t.Fatal(err)
	}
	runtime := &retryRuntime{commandID: "fenced-input"}
	worker := &DeliveryWorker{Store: queueStore, Catalog: testCatalog{EnvironmentSnapshot{
		Name: "environment-fenced", UID: environmentUID, Incarnation: "pod-1",
	}}, Wake: testWake{}, Delivery: runtime}
	worker.init()
	defer worker.queue.ShutDown()
	stale := claimSessionOwner(t, queueStore, "fenced-session")
	expireSessionLease(t, queueStore, stale)
	successor := claimSessionOwner(t, queueStore, "fenced-session")
	session, err := queueStore.GetSession(ctx, "fenced-session")
	if err != nil {
		t.Fatal(err)
	}
	head, err := queueStore.GetDispatch(ctx, "fenced-input")
	if err != nil {
		t.Fatal(err)
	}
	if worker.deliverCommand(ctx, head, EnvironmentSnapshot{UID: environmentUID}, stale, session) {
		t.Fatal("stale Session lease attempted delivery")
	}
	runtime.mu.Lock()
	calls := runtime.calls
	runtime.mu.Unlock()
	if calls != 0 {
		t.Fatalf("stale Session lease allowed %d Runner calls", calls)
	}
	if !worker.deliverCommand(ctx, head, EnvironmentSnapshot{UID: environmentUID}, successor, session) {
		t.Fatal("current Session lease did not attempt delivery")
	}
	runtime.mu.Lock()
	calls = runtime.calls
	runtime.mu.Unlock()
	if calls != 1 {
		t.Fatalf("current Session lease made %d Runner calls, want 1", calls)
	}
}

func (r *retryRuntime) Deliver(_ context.Context, environment EnvironmentSnapshot, _ string, command *commandpb.Command) (*eventlogpb.EventEntry, error) {
	wantID := r.commandID
	if wantID == "" {
		wantID = "worker-input"
	}
	if environment.UID != environmentUID || command.GetCommandId() != wantID {
		return nil, errors.New("wrong delivery identity")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.calls == 1 {
		return nil, status.Error(codes.Unavailable, "lost runner reply")
	}
	return &eventlogpb.EventEntry{Cursor: 1}, nil
}

func (*retryRuntime) CreateSession(context.Context, EnvironmentSnapshot, string, *sessionpb.SessionSpec, *string, store.SessionExecution) error {
	return errors.New("unexpected opening")
}

func TestWorkerRetriesUncertainRunnerReplyUnderCurrentOwner(t *testing.T) {
	ctx := context.Background()
	queueStore := testStore(t, 3)
	if _, err := enqueueWithSession(t, queueStore, ctx, "worker-session", environmentUID, input("worker-input", "hello")); err != nil {
		t.Fatal(err)
	}
	runtime := &retryRuntime{}
	worker := &DeliveryWorker{Store: queueStore, Catalog: testCatalog{EnvironmentSnapshot{
		Name: "environment-worker", UID: environmentUID, Incarnation: "pod-1",
	}}, Wake: testWake{}, Delivery: runtime}
	worker.init()
	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer worker.queue.ShutDown()
	go worker.runQueue(workerCtx)
	if err := worker.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	waitState := func(state dispatcherpb.DeliveryState) *store.Dispatch {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			row, err := queueStore.GetDispatch(ctx, "worker-input")
			if err == nil && row.State == state && (state != store.QueueState || row.Reason == "runner_unreachable: Unavailable: lost runner reply") {
				return row
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("dispatch did not reach %s", state)
		return nil
	}
	queued := waitState(store.QueueState)
	if queued.Reason != "runner_unreachable: Unavailable: lost runner reply" {
		t.Fatalf("uncertain reply should retry: %+v", queued)
	}
	if time.Until(worker.retryFor("worker-session").until) <= 0 {
		t.Fatal("missing retry backoff")
	}
	admitted := waitState(store.AdmittedState)
	if admitted.Admission == nil {
		t.Fatalf("retry was not admitted: %+v", admitted)
	}
	runtime.mu.Lock()
	calls := runtime.calls
	runtime.mu.Unlock()
	if calls != 2 {
		t.Fatalf("runner calls = %d, want 2", calls)
	}
}

type orderedRuntime struct {
	entered chan string
	release chan struct{}
	mu      sync.Mutex
	active  int
	peak    int
}

func (r *orderedRuntime) Deliver(_ context.Context, _ EnvironmentSnapshot, _ string, command *commandpb.Command) (*eventlogpb.EventEntry, error) {
	r.mu.Lock()
	r.active++
	if r.active > r.peak {
		r.peak = r.active
	}
	r.mu.Unlock()
	r.entered <- command.GetCommandId()
	<-r.release
	r.mu.Lock()
	r.active--
	r.mu.Unlock()
	return &eventlogpb.EventEntry{Cursor: 1}, nil
}

func (*orderedRuntime) CreateSession(context.Context, EnvironmentSnapshot, string, *sessionpb.SessionSpec, *string, store.SessionExecution) error {
	return errors.New("unexpected opening")
}

func TestWorkerSerializesCommandsPerSession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	queueStore := testStore(t, 3)
	for _, id := range []string{"ordered-1", "ordered-2"} {
		if _, err := enqueueWithSession(t, queueStore, ctx, "ordered-session", environmentUID, input(id, id)); err != nil {
			t.Fatal(err)
		}
	}
	runtime := &orderedRuntime{entered: make(chan string, 2), release: make(chan struct{}, 2)}
	worker := &DeliveryWorker{Store: queueStore, Catalog: testCatalog{EnvironmentSnapshot{
		Name: "environment-ordered", UID: environmentUID, Incarnation: "pod-1",
	}}, Wake: testWake{}, Delivery: runtime}
	worker.init()
	defer worker.queue.ShutDown()
	go worker.runQueue(ctx)
	go worker.runQueue(ctx)
	if err := worker.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ordered-1", "ordered-2"} {
		select {
		case got := <-runtime.entered:
			if got != want {
				t.Fatalf("delivery order = %s, want %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("missing %s delivery", want)
		}
		if err := worker.reconcile(ctx); err != nil {
			t.Fatal(err)
		}
		runtime.release <- struct{}{}
	}
	runtime.mu.Lock()
	peak := runtime.peak
	runtime.mu.Unlock()
	if peak != 1 {
		t.Fatalf("parallel deliveries for one Session: %d", peak)
	}
}

func TestCentralCommandsAndInterruptIgnoreExecutorReadiness(t *testing.T) {
	ctx := admitted(t)
	queueStore := testStore(t, 3)
	spec := sessionSpecFor(sessionpb.Harness_HARNESS_CENTRAL_SAMPLER, environmentUID)
	opening, err := createSession(queueStore, ctx, "central-unready-session", environmentUID, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	row, err := enqueueWithSession(t, queueStore, ctx, opening.SessionID, environmentUID, input("central-unready-input", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	environment, _, _ := (oneEnvironment{blocker: "environment_suspended"}).GetEnvironmentSnapshot(ctx, environmentUID)
	worker := &DeliveryWorker{Store: queueStore}
	worker.init()
	defer worker.queue.ShutDown()
	deliveryOwner := claimSessionOwner(t, queueStore, opening.SessionID)
	if ready, err := worker.prepareSession(ctx, opening, environment, deliveryOwner); err != nil || !ready {
		t.Fatalf("central opening readiness %v %v", ready, err)
	}
	if ready, err := worker.prepareDispatch(ctx, row, environment, deliveryOwner); err != nil || !ready {
		t.Fatalf("central command readiness %v %v", ready, err)
	}
	service := &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queueStore, DispatcherServices: sets.New(peertls.AppURI), Environments: oneEnvironment{blocker: "environment_suspended"}}
	result, err := service.InterruptTurn(ctx, &dispatcherpb.InterruptTurnRequest{CommandId: "central-interrupt", SessionId: opening.SessionID, TurnId: "active-turn"})
	if err != nil || result.GetDispatch().GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER {
		t.Fatalf("central interrupt: %v %v", result, err)
	}
}

func TestCreateSessionRecoversExistingFixedExecutorReceipt(t *testing.T) {
	ctx := admitted(t)
	queueStore := testStore(t, 3)
	service := &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queueStore, DispatcherServices: sets.New(peertls.AppURI), Environments: oneEnvironment{blocker: "environment_suspended"}, CentralTarget: &dispatcherconfig.CentralSampler{Target: proto.String("configured")}}
	request := &dispatcherpb.CreateSessionRequest{
		SessionId: uuid.NewString(), IdentityUid: new(testExecutionIdentity().GetUid()),
		Spec: samplerSpec(new(environmentUID)),
	}
	// The Store fixture represents a placement accepted before fixed-executor creates were refused.
	request.Spec.Model, request.Spec.Cwd = "test-model", "/test"
	if _, err := createSession(queueStore, ctx, request.SessionId, environmentUID, request.Spec, nil); err != nil {
		t.Fatal(err)
	}
	opened, err := service.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: request.SessionId})
	if err != nil || opened.GetSession().GetPlacementGeneration() != 1 || opened.GetSession().GetPlacement().GetCentralSamplerV1().GetExecutorEnvironmentUid() != environmentUID {
		t.Fatalf("existing central opening: %v, %v", opened, err)
	}
	retry := proto.CloneOf(request)
	retried, err := service.CreateSession(ctx, retry)
	if err != nil {
		t.Fatalf("retry with the same Identity UID: %v", err)
	}
	if retried.GetSession().GetPlacement().GetCentralSamplerV1().GetExecutorEnvironmentUid() != environmentUID {
		t.Fatalf("central retry changed placement: %v", retried.GetSession())
	}
	retry.Spec.ProtoReflect().SetUnknown([]byte{0xa0, 0x06, 1})
	if _, err := service.CreateSession(ctx, retry); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("ignored unrelated field: %v", err)
	}
	service.CentralTarget = nil
	request.SessionId = uuid.NewString()
	request.Spec = samplerSpec(nil)
	if _, err := service.CreateSession(ctx, request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("disabled sampler accepted: %v", err)
	}
}

func TestSamplerSessionWithoutEnvironmentDeliversMailboxNotice(t *testing.T) {
	ctx := admitted(t)
	queueStore := testStore(t, 3)
	names := identityNames(testExecutionIdentity())
	service := &Service{
		IdentityNames: names, Store: queueStore, DispatcherServices: sets.New(peertls.AppURI),
		CentralTarget: &dispatcherconfig.CentralSampler{Target: proto.String("test-sampler")},
	}
	request := &dispatcherpb.CreateSessionRequest{
		SessionId: uuid.NewString(), IdentityUid: new(testExecutionIdentity().GetUid()),
		Spec: &sessionpb.SessionSpec{Placement: &sessionpb.SessionPlacement{
			Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{}},
		}},
	}
	for _, opt := range []func(*dispatcherpb.CreateSessionRequest){
		func(r *dispatcherpb.CreateSessionRequest) { r.SetupScript = proto.String("") },
		func(r *dispatcherpb.CreateSessionRequest) { r.Spec.Cwd = "/test-workspace" },
	} {
		bad := proto.CloneOf(request)
		opt(bad)
		if _, err := service.CreateSession(ctx, bad); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("Environment-free Session accepted an Environment setting: %v", err)
		}
	}
	opened, err := service.CreateSession(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if got := opened.GetSession().GetPlacementGeneration(); got != 1 {
		t.Fatalf("initial placement generation = %d, want 1", got)
	}
	if _, err := service.CreateSession(ctx, proto.CloneOf(request)); err != nil {
		t.Fatalf("retry Environment-free opening: %v", err)
	}
	if _, err := queueStore.AppendMailboxMessage(ctx, request.SessionId, store.MailboxMessage{
		SenderIdentityUID: testExecutionIdentity().GetUid(), IdempotencyKey: "test-notice", Body: "test message",
	}, store.MailboxLimits{MessageBodyBytes: 1024, UnacknowledgedMessagesPerSender: 4},
		store.ServiceCaller{SPIFFEID: peertls.AppURI}); err != nil {
		t.Fatal(err)
	}
	if _, err := queueStore.PrepareDueMailboxNotices(ctx, time.Now().Add(time.Minute),
		store.NoticeDebounce{Quiet: time.Second, MaxWait: time.Second, BatchableMaxWait: time.Second},
		store.ServiceCaller{SPIFFEID: peertls.SessionsURI}); err != nil {
		t.Fatal(err)
	}
	notice, err := queueStore.LatestMailboxNotice(ctx, request.SessionId)
	if err != nil || notice == nil || notice.ThroughCursor != 1 {
		t.Fatalf("mailbox notice = %+v, %v", notice, err)
	}
	runtime := &acceptingRuntime{calls: make(chan string, 2)}
	worker := &DeliveryWorker{Store: queueStore, IdentityNames: names, Delivery: runtime}
	worker.init()
	defer worker.queue.ShutDown()
	for range 2 {
		if err := worker.processSession(ctx, request.SessionId); err != nil {
			t.Fatal(err)
		}
	}
	if len(runtime.calls) != 2 || <-runtime.calls != "opening:"+request.SessionId || <-runtime.calls != notice.CommandID {
		t.Fatal("opening and mailbox notice did not reach the Sampler in order")
	}
	delivered, err := queueStore.GetDispatch(ctx, notice.CommandID)
	if err != nil || delivered.State != store.AdmittedState || delivered.EnvironmentUID != "" {
		t.Fatalf("mailbox dispatch = %+v, %v", delivered, err)
	}
}

func TestSamplerSessionWithoutEnvironmentRejectsDeletedIdentity(t *testing.T) {
	ctx := admitted(t)
	queueStore := testStore(t, 3)
	identity := testExecutionIdentity()
	names := identityNames(identity)
	lookup := func(uid string) (auth.Identity, bool, error) { return names(uid) }
	service, err := NewService(&Service{
		IdentityNames: lookup, Store: queueStore, DispatcherServices: sets.New(peertls.AppURI),
		CentralTarget: &dispatcherconfig.CentralSampler{Target: proto.String("test-sampler")},
	})
	if err != nil {
		t.Fatal(err)
	}
	open := func() string {
		t.Helper()
		request := &dispatcherpb.CreateSessionRequest{
			SessionId: uuid.NewString(), IdentityUid: new(identity.GetUid()),
			Spec: &sessionpb.SessionSpec{Placement: &sessionpb.SessionPlacement{
				Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{}},
			}},
		}
		if _, err := service.CreateSession(ctx, request); err != nil {
			t.Fatal(err)
		}
		return request.SessionId
	}
	materialized, waiting := open(), open()
	runtime := &acceptingRuntime{calls: make(chan string, 3)}
	worker, err := NewDeliveryWorker(&DeliveryWorker{Store: queueStore, IdentityNames: lookup, Delivery: runtime})
	if err != nil {
		t.Fatal(err)
	}
	worker.init()
	defer worker.queue.ShutDown()
	if err := worker.processSession(ctx, materialized); err != nil {
		t.Fatal(err)
	}
	if len(runtime.calls) != 1 || <-runtime.calls != "opening:"+materialized {
		t.Fatal("live Identity did not reach the Sampler for opening")
	}
	queued := &dispatcherpb.SubmitInputRequest{SessionId: materialized, CommandId: uuid.NewString(), Text: "keep this queued"}
	if _, err := service.SubmitInput(ctx, queued); err != nil {
		t.Fatal(err)
	}

	names = identityNames()
	refused := &dispatcherpb.SubmitInputRequest{SessionId: materialized, CommandId: uuid.NewString(), Text: "refuse this input"}
	if _, err := service.SubmitInput(ctx, refused); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("enqueue after Identity deletion: %v, want FailedPrecondition", err)
	}
	if _, err := queueStore.GetDispatch(ctx, refused.GetCommandId()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("refused command was recorded: %v", err)
	}
	for _, id := range []string{materialized, waiting} {
		if err := worker.processSession(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	dispatch, err := queueStore.GetDispatch(ctx, queued.GetCommandId())
	if err != nil || dispatch.State != store.FailedState || dispatch.Reason != "execution_identity_deleted" {
		t.Fatalf("queued dispatch = %+v, %v; want failure for deleted Identity", dispatch, err)
	}
	session, err := queueStore.GetSession(ctx, waiting)
	if err != nil || session.State != store.SessionFailedState || session.Reason != "execution_identity_deleted" {
		t.Fatalf("queued opening = %+v, %v; want failure for deleted Identity", session, err)
	}
	if len(runtime.calls) != 0 {
		t.Fatal("work reached the Sampler after Identity deletion")
	}
}

func TestCreateSessionRejectsNonCanonicalUUIDBeforeRecording(t *testing.T) {
	ctx := admitted(t)
	queueStore := testStore(t, 3)
	service := &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queueStore}
	canonical := "abcdefab-cdef-4abc-8def-abcdefabcdef"
	for _, sessionID := range []string{
		"not-a-uuid",
		"00000000-0000-0000-0000-000000000000",
		strings.ToUpper(canonical),
		strings.ReplaceAll(canonical, "-", ""),
		"{" + canonical + "}",
		"urn:uuid:" + canonical,
	} {
		t.Run(sessionID, func(t *testing.T) {
			_, err := service.CreateSession(ctx, &dispatcherpb.CreateSessionRequest{SessionId: sessionID})
			if status.Code(err) != codes.InvalidArgument || status.Convert(err).Message() != "session_id must be a canonical UUID" {
				t.Fatalf("CreateSession(%q) = %v, want canonical UUID InvalidArgument", sessionID, err)
			}
			var recorded bool
			if err := queueStore.DB.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM session_record WHERE session_id=$1)", sessionID).Scan(&recorded); err != nil {
				t.Fatal(err)
			}
			if recorded {
				t.Fatalf("CreateSession(%q) created a durable opening", sessionID)
			}
		})
	}
}

type deletedDuringLookup struct {
	snapshot EnvironmentSnapshot
	cleanup  func()
}

func (s deletedDuringLookup) GetEnvironmentSnapshot(context.Context, string) (EnvironmentSnapshot, bool, error) {
	// The inventory read preceded cleanup, but its caller resumes afterward.
	s.cleanup()
	return s.snapshot, true, nil
}

func (deletedDuringLookup) GetExecutionIdentity(context.Context, EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	return testExecutionIdentity(), true, nil
}

func TestEnvironmentCleanupFencesStaleAdmissionAcrossReplicas(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
			queueStore, databaseURL := testStoreWithURL(t, 3)
			ctx := admitted(t)
			uid, sessionID := uuid.NewString(), uuid.NewString()
			if existing {
				// Keep existing work distinct from this fresh admission. An exact
				// retained retry does not consult inventory or trigger its cleanup hook.
				if _, err := createSession(queueStore, ctx, uuid.NewString(), uid, &sessionpb.SessionSpec{}, nil); err != nil {
					t.Fatal(err)
				}
			}
			// Independent connections and Store instances represent another replica or a restart.
			db := postgres.Open(t, databaseURL)
			restarted := store.NewIsolatedStoreForTest(db, 3)
			service := &Service{
				Store: restarted, DispatcherServices: sets.New(peertls.AppURI), IdentityNames: identityNames(testExecutionIdentity()),
				Environments: deletedDuringLookup{
					snapshot: EnvironmentSnapshot{Name: "environment-api", UID: uid},
					cleanup: func() {
						if err := queueStore.EndEnvironment(ctx, uid); err != nil {
							t.Fatal(err)
						}
					},
				},
			}
			_, err := service.CreateSession(ctx, nativeCreateRequest(sessionID, uid, testExecutionIdentity()))
			if status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("opening after cleanup: %v", err)
			}
			_, err = service.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
				CommandId: uuid.NewString(), SessionId: sessionID, Text: "hello",
			})
			if status.Code(err) != codes.NotFound {
				t.Fatalf("privileged command after cleanup: %v", err)
			}
			if _, err := restarted.GetSession(ctx, sessionID); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("opening resurrected: %v", err)
			}
			if existing {
				retained, err := restarted.ListSessionsForCaller(ctx, "", 10, testStoreCaller())
				if err != nil || len(retained) != 1 || retained[0].EnvironmentDeletedAt == nil || retained[0].State != store.SessionFailedState {
					t.Fatalf("Session lost during cleanup: %+v %v", retained, err)
				}
			}
			if uids, err := restarted.ListEnvironmentUIDs(ctx); err != nil || len(uids) != 0 {
				t.Fatalf("live queue/ownership state resurrected: %v %v", uids, err)
			}
			// There is no UUID tombstone. This deliberately reuses the ID to test the
			// limit of the caller contract; retained History may reject the new writer.
			if _, err := createSession(restarted, ctx, sessionID, uuid.NewString(), &sessionpb.SessionSpec{}, nil); err != nil {
				t.Fatalf("forgotten Session ID unexpectedly retained after cleanup: %v", err)
			}
		})
	}
}

type deletionCheckCatalog struct {
	growingCatalog
	afterSnapshot func()
	currentError  error
}

func (c *deletionCheckCatalog) ListEnvironments(context.Context) ([]EnvironmentSnapshot, error) {
	before := slices.Clone(c.environments)
	c.afterSnapshot()
	return before, nil
}

func (c *deletionCheckCatalog) CurrentEnvironmentUIDs(ctx context.Context) (map[string]struct{}, error) {
	if c.currentError != nil {
		return nil, c.currentError
	}
	return c.growingCatalog.CurrentEnvironmentUIDs(ctx)
}

func TestCleanupConfirmsAbsenceAfterReadingStoredWork(t *testing.T) {
	for _, currentState := range []string{"live", "absent", "unavailable"} {
		t.Run(currentState, func(t *testing.T) {
			queueStore := testStore(t, 3)
			ctx := t.Context()
			uid, sessionID := uuid.NewString(), uuid.NewString()
			catalog := &deletionCheckCatalog{}
			catalog.afterSnapshot = func() {
				// A live environment and its opening appear after the worker's first
				// inventory snapshot, before it enumerates the database's stored UIDs.
				if currentState == "live" {
					catalog.environments = []EnvironmentSnapshot{{Name: "new-environment", UID: uid}}
				}
				if _, err := createSession(queueStore, ctx, sessionID, uid, &sessionpb.SessionSpec{}, nil); err != nil {
					t.Fatal(err)
				}
			}
			if currentState == "unavailable" {
				catalog.currentError = errors.New("inventory unavailable")
			}
			worker := &DeliveryWorker{Store: queueStore, Catalog: catalog}
			worker.init()
			defer worker.queue.ShutDown()
			err := worker.reconcile(ctx)
			if !errors.Is(err, catalog.currentError) {
				t.Fatalf("reconcile: got %v, want %v", err, catalog.currentError)
			}
			if currentState == "absent" {
				row, err := queueStore.GetSession(ctx, sessionID)
				if err != nil || row.EnvironmentDeletedAt == nil || row.State != store.SessionFailedState {
					t.Fatalf("absent environment Session not retained and settled: %+v %v", row, err)
				}
				if _, err := createSession(queueStore, ctx, uuid.NewString(), uid, &sessionpb.SessionSpec{}, nil); !errors.Is(err, store.ErrEnvironmentDeleted) {
					t.Fatalf("absent environment not fenced: %v", err)
				}
				return
			}
			if _, err := queueStore.GetSession(ctx, sessionID); err != nil {
				t.Fatalf("live opening removed: %v", err)
			}
			if _, err := createSession(queueStore, ctx, uuid.NewString(), uid, &sessionpb.SessionSpec{}, nil); err != nil {
				t.Fatalf("live environment admission fenced: %v", err)
			}
		})
	}
}

type openingOutcomeRuntime struct {
	acceptingRuntime
	err error
}

func (r *openingOutcomeRuntime) CreateSession(_ context.Context, _ EnvironmentSnapshot, id string, _ *sessionpb.SessionSpec, _ *string, _ store.SessionExecution) error {
	r.calls <- "opening:" + id
	return r.err
}

func TestSessionOutcomesFenceQueuedWork(t *testing.T) {
	cases := []struct {
		name         string
		code         codes.Code
		openingState dispatcherpb.SessionStatus_Materialization
		commandState dispatcherpb.DeliveryState
	}{
		{"invalid request", codes.InvalidArgument, store.SessionFailedState, store.FailedState},
		{"conflicting request", codes.AlreadyExists, store.SessionFailedState, store.FailedState},
		{"unknown response", codes.Unknown, store.SessionUnknownState, store.QueueState},
		{"internal response", codes.Internal, store.SessionUnknownState, store.QueueState},
		{"resource exhaustion", codes.ResourceExhausted, store.SessionUnknownState, store.QueueState},
		{"unproven precondition", codes.FailedPrecondition, store.SessionUnknownState, store.QueueState},
		{"unavailable reservation", codes.Unavailable, store.SessionWaitingState, store.QueueState},
		{"lost reservation response", codes.DeadlineExceeded, store.SessionWaitingState, store.QueueState},
		{"admitted", codes.OK, store.SessionAcceptedState, store.AdmittedState},
	}
	for _, harness := range []sessionpb.Harness{sessionpb.Harness_HARNESS_CODEX, sessionpb.Harness_HARNESS_CENTRAL_SAMPLER} {
		for _, test := range cases {
			t.Run(harness.String()+"/"+test.name, func(t *testing.T) {
				if harness == sessionpb.Harness_HARNESS_CENTRAL_SAMPLER && (test.code == codes.InvalidArgument || test.code == codes.AlreadyExists) {
					test.openingState, test.commandState = store.SessionUnknownState, store.QueueState
				}
				ctx := t.Context()
				queueStore := testStore(t, 3)
				sessionID, uid, commandID := uuid.NewString(), uuid.NewString(), uuid.NewString()
				environment := EnvironmentSnapshot{Name: "test-materialization", UID: uid, Incarnation: "test-incarnation"}
				spec := sessionSpecFor(harness, uid)
				if _, err := createSession(queueStore, ctx, sessionID, uid, spec, nil); err != nil {
					t.Fatal(err)
				}
				command := input(commandID, "queued before owner response")
				if _, err := enqueueWithSession(t, queueStore, ctx, sessionID, uid, command); err != nil {
					t.Fatal(err)
				}
				runtime := &openingOutcomeRuntime{acceptingRuntime: acceptingRuntime{calls: make(chan string, 3)}, err: status.Error(test.code, "test owner response")}
				worker := &DeliveryWorker{Store: queueStore, Catalog: testCatalog{environment: environment}, Delivery: runtime}
				worker.init()
				defer worker.queue.ShutDown()
				if harness == sessionpb.Harness_HARNESS_CENTRAL_SAMPLER && test.code == codes.InvalidArgument {
					// An earlier request may have reserved the Session before its response was lost.
					runtime.err = status.Error(codes.DeadlineExceeded, "lost reservation response")
					if err := worker.processSession(ctx, sessionID); err != nil {
						t.Fatal(err)
					}
					if len(runtime.calls) != 1 || <-runtime.calls != "opening:"+sessionID {
						t.Fatal("first opening did not reach owner")
					}
					worker.clearRetry(sessionID)
					runtime.err = status.Error(test.code, "test owner response")
				}
				if err := worker.reconcile(ctx); err != nil {
					t.Fatal(err)
				}
				if err := worker.processSession(ctx, sessionID); err != nil {
					t.Fatal(err)
				}
				if len(runtime.calls) != 1 || <-runtime.calls != "opening:"+sessionID {
					t.Fatal("opening did not reach owner exactly once")
				}
				if retry, err := createSession(queueStore, ctx, sessionID, uid, spec, nil); err != nil || retry.State != test.openingState {
					t.Fatalf("opening receipt retry: %+v %v", retry, err)
				} else if test.openingState == store.SessionUnknownState && (!strings.HasPrefix(retry.Reason, "session_materialization_unconfirmed: ") || !strings.Contains(retry.Reason, "test owner response")) {
					t.Fatalf("uncertain Session reason lost owner evidence: %q", retry.Reason)
				}
				if test.openingState == store.SessionFailedState || test.openingState == store.SessionUnknownState {
					if _, err := enqueueWithSession(t, queueStore, ctx, sessionID, uid, input(uuid.NewString(), "after owner response")); !errors.Is(err, store.ErrSessionUnconfirmed) || status.Code(apiError(ctx, err)) != codes.FailedPrecondition {
						t.Fatalf("new command accepted after terminal opening: %v", err)
					}
					deliveryOwner := claimSessionOwner(t, queueStore, sessionID)
					if _, err := queueStore.RecoverSession(ctx, deliveryOwner); err != nil {
						t.Fatal(err)
					}
					if err := queueStore.ReleaseSessionLease(ctx, deliveryOwner); err != nil {
						t.Fatal(err)
					}
					// A later suspended environment must not cause wake or redelivery.
					environment.Blocker, environment.WakeOnSend = "environment_suspended", true
					worker.Catalog = testCatalog{environment: environment}
				}
				wake := &scriptedWake{}
				worker.Wake = wake
				if test.openingState == store.SessionWaitingState {
					// Make the retry eligible without depending on how long the database calls take.
					if retry := worker.retryFor(sessionID); retry.workID != "session:"+sessionID {
						t.Fatalf("retry scheduled for %q, want opening %s", retry.workID, sessionID)
					}
					worker.clearRetry(sessionID)
				}
				if err := worker.processSession(ctx, sessionID); err != nil {
					t.Fatal(err)
				}
				row, err := queueStore.GetDispatch(ctx, commandID)
				if err != nil || row.State != test.commandState {
					t.Fatalf("dependent command: %+v %v", row, err)
				}
				if retry, err := enqueueWithSession(t, queueStore, ctx, sessionID, uid, command); err != nil || retry.State != row.State || retry.Position != row.Position {
					t.Fatalf("existing command receipt retry: %+v %v", retry, err)
				}
				if test.commandState == store.FailedState && row.Reason != "session_rejected" {
					t.Fatalf("unsent rejection reason: %s", row.Reason)
				}
				if test.openingState == store.SessionUnknownState && row.Reason != "session_unconfirmed" {
					t.Fatalf("uncertain opening blocker: %s", row.Reason)
				}
				if len(wake.callers) != 0 {
					t.Fatal("unconfirmed opening attempted wake")
				}
				if test.commandState == store.AdmittedState {
					if len(runtime.calls) != 1 || <-runtime.calls != commandID || row.Admission == nil {
						t.Fatal("admitted opening did not release its command")
					}
					return
				}
				if test.openingState == store.SessionWaitingState {
					if len(runtime.calls) != 1 || <-runtime.calls != "opening:"+sessionID {
						t.Fatal("retry did not send the same opening exactly once")
					}
				}
				if len(runtime.calls) != 0 || row.Admission != nil {
					t.Fatal("unconfirmed opening delivered or replayed work")
				}
			})
		}
	}
}

func TestUnprovenSessionFailureHoldsCommandsAndPreservesOtherPaths(t *testing.T) {
	for _, harness := range []sessionpb.Harness{sessionpb.Harness_HARNESS_CODEX, sessionpb.Harness_HARNESS_CENTRAL_SAMPLER} {
		t.Run(harness.String(), func(t *testing.T) {
			ctx := t.Context()
			queueStore := testStore(t, 3)
			sessionID, uid, commandID := uuid.NewString(), uuid.NewString(), uuid.NewString()
			environment := EnvironmentSnapshot{Name: "test-unproven", UID: uid, Incarnation: "test-incarnation"}
			spec := sessionSpecFor(harness, uid)
			if _, err := createSession(queueStore, ctx, sessionID, uid, spec, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := enqueueWithSession(t, queueStore, ctx, sessionID, uid, input(commandID, "pending")); err != nil {
				t.Fatal(err)
			}
			runtime := &acceptingRuntime{calls: make(chan string, 1)}
			worker := &DeliveryWorker{Store: queueStore, Catalog: testCatalog{environment: environment}, Delivery: runtime}
			worker.init()
			defer worker.queue.ShutDown()
			if err := worker.reconcile(ctx); err != nil {
				t.Fatal(err)
			}
			deliveryOwner := claimSessionOwner(t, queueStore, sessionID)
			if _, err := queueStore.SettleSession(ctx, sessionID, deliveryOwner, []dispatcherpb.SessionStatus_Materialization{store.SessionWaitingState}, store.SessionFailedState, "old unproven outcome"); err != nil {
				t.Fatal(err)
			}
			if err := queueStore.ReleaseSessionLease(ctx, deliveryOwner); err != nil {
				t.Fatal(err)
			}
			if err := worker.processSession(ctx, sessionID); err != nil {
				t.Fatal(err)
			}
			row, err := queueStore.GetDispatch(ctx, commandID)
			if err != nil {
				t.Fatal(err)
			}
			if row.State != store.QueueState || row.Reason != "session_unconfirmed" || len(runtime.calls) != 0 {
				t.Fatalf("unproven failure did not hold work: %+v", row)
			}
			if _, err := queueStore.CancelForCaller(ctx, commandID, testStoreCaller()); err != nil {
				t.Fatalf("held command cannot be cancelled: %v", err)
			}
		})
	}
}

func TestEveryCommandAdmissionRequiresSession(t *testing.T) {
	ctx := admitted(t)
	queueStore := testStore(t, 3)
	service := &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queueStore, DispatcherServices: sets.New(peertls.AppURI), Environments: oneEnvironment{}}
	for _, invoke := range []func() error{
		func() error {
			_, err := service.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{CommandId: "missing-input", SessionId: "missing", Text: "input"})
			return err
		},
		func() error {
			_, err := service.ChangeModel(ctx, &dispatcherpb.ChangeModelRequest{CommandId: "missing-model", SessionId: "missing", Model: "model"})
			return err
		},
		func() error {
			_, err := service.ChangeReasoningEffort(ctx, &dispatcherpb.ChangeReasoningEffortRequest{CommandId: "missing-effort", SessionId: "missing", Effort: "high"})
			return err
		},
		func() error {
			_, err := service.InterruptTurn(ctx, &dispatcherpb.InterruptTurnRequest{CommandId: "missing-interrupt", SessionId: "missing", TurnId: "turn"})
			return err
		},
	} {
		if err := invoke(); status.Code(err) != codes.NotFound {
			t.Fatalf("missing Session command: %v", err)
		}
	}
	if _, err := queueStore.Enqueue(ctx, "missing", environmentUID, input(uuid.NewString(), "input"), testStoreCaller()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("store missing Session: %v", err)
	}
	if got := postgres.Count(t, queueStore.DB, "SELECT count(*) FROM dispatch_record WHERE session_id = $1", "missing"); got != 0 {
		t.Fatalf("missing Session left %d Dispatch rows", got)
	}
}

func TestPrivilegedCommandsRequireLiveSessionPlacement(t *testing.T) {
	ctx := admitted(t)
	queueStore := testStore(t, 3)
	sessionID := uuid.NewString()
	if _, err := createSession(queueStore, ctx, sessionID, uuid.NewString(), &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	service := &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queueStore, DispatcherServices: sets.New(peertls.AppURI), Environments: oneEnvironment{}}
	for _, invoke := range []func() error{
		func() error {
			_, err := service.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{CommandId: uuid.NewString(), SessionId: sessionID, Text: "input"})
			return err
		},
		func() error {
			_, err := service.ChangeModel(ctx, &dispatcherpb.ChangeModelRequest{CommandId: uuid.NewString(), SessionId: sessionID, Model: "model"})
			return err
		},
		func() error {
			_, err := service.ChangeReasoningEffort(ctx, &dispatcherpb.ChangeReasoningEffortRequest{CommandId: uuid.NewString(), SessionId: sessionID, Effort: "high"})
			return err
		},
		func() error {
			_, err := service.InterruptTurn(ctx, &dispatcherpb.InterruptTurnRequest{CommandId: uuid.NewString(), SessionId: sessionID, TurnId: "turn"})
			return err
		},
	} {
		if err := invoke(); status.Code(err) != codes.NotFound {
			t.Fatalf("cross-placement command: %v", err)
		}
	}
	if got := postgres.Count(t, queueStore.DB, "SELECT count(*) FROM dispatch_record WHERE session_id = $1", sessionID); got != 0 {
		t.Fatalf("cross-placement command left %d Dispatch rows", got)
	}
}

func TestCommandAdmissionRechecksSessionAfterConcurrentDeletion(t *testing.T) {
	for _, privileged := range []bool{false, true} {
		t.Run(fmt.Sprint(privileged), func(t *testing.T) {
			queueStore, databaseURL := testStoreWithURL(t, 3)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var admission store.Caller
			if privileged {
				admission = testStoreCaller()
			} else {
				admission = store.IdentityCaller{Identity: testExecutionIdentity(), Proof: store.IdentitySVID{}}
			}
			sessionID := uuid.NewString()
			if _, err := createSession(queueStore, ctx, sessionID, environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
				t.Fatal(err)
			}
			// Simulate the API's successful read before the concurrent delete.
			if _, err := queueStore.GetSessionForCaller(ctx, sessionID, admission); err != nil {
				t.Fatal(err)
			}
			deletion, err := queueStore.DB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer deletion.Rollback()
			if _, err := deletion.ExecContext(ctx, "DELETE FROM session_record WHERE session_id=$1", sessionID); err != nil {
				t.Fatal(err)
			}
			deletionPID := postgres.BackendPID(t, ctx, deletion)
			db := postgres.Open(t, databaseURL)
			db.SetMaxOpenConns(1)
			admissionPID := postgres.BackendPID(t, ctx, db)
			result := make(chan error, 1)
			go func() {
				_, err := store.NewIsolatedStoreForTest(db, 3).Enqueue(ctx, sessionID, environmentUID, input(uuid.NewString(), "input"), admission)
				result <- err
			}()
			postgres.WaitForBlocker(t, ctx, queueStore.DB, admissionPID, deletionPID)
			if err := deletion.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-result; !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("deleted Session admitted command: %v", err)
			}
			if got := postgres.Count(t, queueStore.DB, "SELECT count(*) FROM dispatch_record WHERE session_id = $1", sessionID); got != 0 {
				t.Fatalf("deleted Session left %d Dispatch rows", got)
			}
		})
	}
}

type deletingSessionInventory struct {
	oneEnvironment
	queueStore *store.Store
	sessionID  string
	identity   *identitypb.Identity
	calls      int
}

func (i *deletingSessionInventory) GetExecutionIdentity(ctx context.Context, _ EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	i.calls++
	_, err := i.queueStore.DB.ExecContext(ctx, "DELETE FROM session_record WHERE session_id=$1", i.sessionID)
	return i.identity, true, err
}

func TestInterruptRechecksSessionAfterLiveAuthorization(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	const policyNamespace = "interrupt-recheck-policies"
	policy := policyservice.New(t, policyNamespace, peertls.SessionDispatcherURI)
	workload := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, "interrupt-recheck")
	svids := workload.SVIDResolver(t, []string{caller.Namespace}, policy.View())
	ctx := captureAdmission(t, auth.AnySubject(svids), workload.URI)
	queueStore := testStore(t, 3)
	identity := &identitypb.Identity{Name: workload.Identity.Name, Uid: string(workload.Identity.UID)}
	admission := store.IdentityCaller{Identity: identity, Proof: store.IdentitySVID{}}
	sessionID := uuid.NewString()
	spec := &sessionpb.SessionSpec{}
	if _, err := createSessionForCaller(queueStore, ctx, sessionID, environmentUID, spec, nil, identity, admission); err != nil {
		t.Fatal(err)
	}
	inventory := &deletingSessionInventory{queueStore: queueStore, sessionID: sessionID, identity: identity}
	service := &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queueStore, Environments: inventory}
	if _, err := service.InterruptTurn(ctx, &dispatcherpb.InterruptTurnRequest{SessionId: sessionID, CommandId: "deleted-interrupt", TurnId: "turn"}); status.Code(err) != codes.NotFound {
		t.Fatalf("deleted Session interrupt: %v", err)
	}
	if inventory.calls != 1 {
		t.Fatalf("live Identity checks = %d, want one", inventory.calls)
	}
	if _, err := queueStore.GetDispatch(ctx, "deleted-interrupt"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted Session admitted interrupt: %v", err)
	}
}

// The external boundary observes the committed marker before returning a lost
// admission reply. Requeue and recovery cannot turn that attempt into unsent work.
type attemptProbeRuntime struct {
	*retryRuntime
	before func()
}

func (r *attemptProbeRuntime) Deliver(ctx context.Context, environment EnvironmentSnapshot, sessionID string, command *commandpb.Command) (*eventlogpb.EventEntry, error) {
	r.before()
	return r.retryRuntime.Deliver(ctx, environment, sessionID, command)
}

func TestDeletionAfterLostCommandReplyRemainsUnknown(t *testing.T) {
	ctx := t.Context()
	queueStore := testStore(t, 3)
	head, err := enqueueWithSession(t, queueStore, ctx, "lost-reply-session", environmentUID, input("worker-input", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	deliveryOwner := claimSessionOwner(t, queueStore, head.SessionID)
	session, err := queueStore.GetSession(ctx, head.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	worker := &DeliveryWorker{Store: queueStore, Catalog: testCatalog{}, Delivery: &attemptProbeRuntime{retryRuntime: &retryRuntime{}, before: func() {
		row, err := queueStore.GetDispatch(ctx, head.CommandID)
		if err != nil || !row.DeliveryAttempted || row.State != store.DeliveringState {
			t.Fatalf("RPC preceded durable marker: %+v, %v", row, err)
		}
	}}}
	worker.init()
	defer worker.queue.ShutDown()
	if !worker.deliverCommand(ctx, head, EnvironmentSnapshot{Name: "environment-worker", UID: environmentUID, Incarnation: "pod-1"}, deliveryOwner, session) {
		t.Fatal("worker did not attempt delivery")
	}
	queued, err := queueStore.GetDispatch(ctx, head.CommandID)
	if err != nil || queued.State != store.QueueState || !queued.DeliveryAttempted {
		t.Fatalf("lost reply requeue: %+v, %v", queued, err)
	}
	if _, err := queueStore.CancelForCaller(ctx, head.CommandID, testStoreCaller()); !errors.Is(err, store.ErrNotCancellable) {
		t.Fatalf("uncertain attempt cancelled as unsent: %v", err)
	}
	if _, err := queueStore.RecoverSession(ctx, deliveryOwner); err != nil {
		t.Fatal(err)
	}
	if worker.workFor(head.SessionID) != head.CommandID {
		t.Fatal("lost reply did not schedule a retry")
	}
	if err := queueStore.EndEnvironment(ctx, environmentUID); err != nil {
		t.Fatal(err)
	}
	// The retry can reach the worker after the Environment is gone.
	if err := worker.processSession(ctx, head.SessionID); err != nil {
		t.Fatal(err)
	}
	if retry, failures := worker.retryFor(head.SessionID), worker.queue.NumRequeues(head.SessionID); retry != (retryState{}) || failures != 0 {
		t.Errorf("deleted Environment left retry %+v and %d failures", retry, failures)
	}
	var state dispatcherpb.DeliveryState
	if err := queueStore.DB.QueryRowContext(ctx, "SELECT state_value FROM dispatch_record WHERE command_id=$1", head.CommandID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != store.UnknownState {
		t.Fatalf("deletion after lost reply = %s, want %s", state, store.UnknownState)
	}
}

func TestUncertainAttemptCannotBecomeKnownFailedOnRetryRefusal(t *testing.T) {
	ctx := t.Context()
	queueStore := testStore(t, 3)
	head, err := enqueueWithSession(t, queueStore, ctx, "retry-refusal-session", environmentUID, input("retry-refusal-input", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	deliveryOwner := claimSessionOwner(t, queueStore, head.SessionID)
	if _, err := queueStore.Settle(ctx, head.CommandID, deliveryOwner, []dispatcherpb.DeliveryState{store.QueueState}, store.DeliveringState, "", nil); err != nil {
		t.Fatal(err)
	}
	if marked, err := queueStore.MarkDeliveryAttempt(ctx, head.CommandID, deliveryOwner); err != nil || !marked {
		t.Fatalf("marker: %t, %v", marked, err)
	}
	if _, err := queueStore.Settle(ctx, head.CommandID, deliveryOwner, []dispatcherpb.DeliveryState{store.DeliveringState}, store.QueueState, "lost_reply", nil); err != nil {
		t.Fatal(err)
	}
	head, err = queueStore.GetDispatch(ctx, head.CommandID)
	if err != nil {
		t.Fatal(err)
	}
	session, err := queueStore.GetSession(ctx, head.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	worker := &DeliveryWorker{Store: queueStore, Catalog: testCatalog{}, Delivery: &rejectingRuntime{err: status.Error(codes.FailedPrecondition, "receiver sealed")}}
	worker.init()
	defer worker.queue.ShutDown()
	if !worker.deliverCommand(ctx, head, EnvironmentSnapshot{UID: environmentUID}, deliveryOwner, session) {
		t.Fatal("retry did not run")
	}
	row, err := queueStore.GetDispatch(ctx, head.CommandID)
	if err != nil || row == nil || row.State != store.UnknownState {
		t.Fatalf("retry refusal overwrote uncertain result: %+v, %v", row, err)
	}
}

// gRPC can return the uncertain codes after the host admitted the command; a refusal admitted nothing.
func TestFirstCommandAttemptFailsOnlyOnRefusal(t *testing.T) {
	for _, test := range []struct {
		code codes.Code
		want dispatcherpb.DeliveryState
	}{
		{codes.Canceled, store.UnknownState},
		{codes.Unknown, store.UnknownState},
		{codes.Internal, store.UnknownState},
		{codes.ResourceExhausted, store.UnknownState},
		{codes.FailedPrecondition, store.FailedState},
		{codes.InvalidArgument, store.FailedState},
		{codes.PermissionDenied, store.FailedState},
	} {
		t.Run(test.code.String(), func(t *testing.T) {
			ctx := t.Context()
			queueStore := testStore(t, 3)
			head, err := enqueueWithSession(t, queueStore, ctx, "first-attempt-session", environmentUID, input("first-attempt-input", "hello"))
			if err != nil {
				t.Fatal(err)
			}
			deliveryOwner := claimSessionOwner(t, queueStore, head.SessionID)
			runtime := &rejectingRuntime{err: status.Error(test.code, "host answer")}
			session, err := queueStore.GetSession(ctx, head.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			worker := &DeliveryWorker{Store: queueStore, Catalog: testCatalog{}, Delivery: runtime}
			worker.init()
			defer worker.queue.ShutDown()
			if !worker.deliverCommand(ctx, head, EnvironmentSnapshot{UID: environmentUID}, deliveryOwner, session) {
				t.Fatal("worker did not attempt delivery")
			}
			if runtime.command.GetCommandId() != head.CommandID {
				t.Fatal("worker did not call the host")
			}
			row, err := queueStore.GetDispatch(ctx, head.CommandID)
			if err != nil || row.State != test.want {
				t.Fatalf("first attempt result: %+v, %v; want %s", row, err, test.want)
			}
			// The app parses this prefix to tell a runner's answer from other reasons.
			if want := fmt.Sprintf("runner %s: host answer", test.code); row.Reason != want {
				t.Fatalf("reason = %q, want %q", row.Reason, want)
			}
		})
	}
}

func TestWakeAssessmentRoundTripsForDispatchAndSession(t *testing.T) {
	ctx := context.Background()
	queueStore := testStore(t, 3)
	uid := uuid.NewString()
	dispatch, err := enqueueWithSession(t, queueStore, ctx, "wake-receipt-session", uid,
		input("wake-receipt-command", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	opening, err := createSession(queueStore, ctx, "wake-receipt-opening", uid,
		&sessionpb.SessionSpec{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]*environmentlifecyclepb.WakeAssessment{
		"dispatch": dispatch.WakeAssessment,
		"opening":  opening.WakeAssessment,
	} {
		if got.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_NOT_EVALUATED {
			t.Fatalf("initial %s wake state = %s", name, got.GetState())
		}
	}
	dispatchOwner := claimSessionOwner(t, queueStore, dispatch.SessionID)
	openingOwner := claimSessionOwner(t, queueStore, opening.SessionID)
	blocker := &environmentlifecyclepb.DeliveryBlocker{Kind: environmentlifecyclepb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_ENVIRONMENT_SUSPENDED}
	assessment := &environmentlifecyclepb.WakeAssessment{
		State:      environmentlifecyclepb.WakeState_WAKE_STATE_DENIED,
		Reason:     environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED,
		ObservedAt: timestamppb.Now(), TargetGeneration: proto.Int64(7),
	}
	if err := queueStore.SetDeliveryAssessment(ctx, dispatch.CommandID, dispatchOwner, false, blocker, assessment); err != nil {
		t.Fatal(err)
	}
	if err := queueStore.SetDeliveryAssessment(ctx, opening.SessionID, openingOwner, true, blocker, assessment); err != nil {
		t.Fatal(err)
	}
	gotDispatch, err := queueStore.GetDispatch(ctx, dispatch.CommandID)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := queueStore.ReadDispatchChanges(ctx, testSessionDispatchFilter(dispatch.SessionID), testStoreCaller(), 0)
	if err != nil || len(changes.Changes) != 1 {
		t.Fatalf("dispatch changes: %+v, %v", changes, err)
	}
	gotSession, err := queueStore.GetSession(ctx, opening.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]struct {
		blocker    *environmentlifecyclepb.DeliveryBlocker
		assessment *environmentlifecyclepb.WakeAssessment
	}{
		"get dispatch":    {gotDispatch.DeliveryBlocker, gotDispatch.WakeAssessment},
		"dispatch change": {changes.Changes[0].Dispatch.DeliveryBlocker, changes.Changes[0].Dispatch.WakeAssessment},
		"opening":         {gotSession.DeliveryBlocker, gotSession.WakeAssessment},
	} {
		if !proto.Equal(got.blocker, blocker) || !proto.Equal(got.assessment, assessment) {
			t.Fatalf("%s assessment: blocker=%v wake=%v", name, got.blocker, got.assessment)
		}
	}
	wireDispatch, err := store.DescribeDispatch(gotDispatch, true)
	if err != nil || !proto.Equal(wireDispatch.GetWakeAssessment(), assessment) || !proto.Equal(wireDispatch.GetDeliveryBlocker(), blocker) {
		t.Fatalf("dispatch projection: %+v %v", wireDispatch, err)
	}
	wireSession, err := DescribeSession(gotSession)
	if err != nil || !proto.Equal(wireSession.GetStatus().GetWakeAssessment(), assessment) || !proto.Equal(wireSession.GetStatus().GetDeliveryBlocker(), blocker) {
		t.Fatalf("opening projection: %+v %v", wireSession, err)
	}
}
