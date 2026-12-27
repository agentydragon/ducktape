package dispatcher

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

type activityCatalog struct {
	testCatalog
	mu       sync.Mutex
	down     dispatcherpb.SessionActivity_EnvironmentDown_Cause
	handlers map[int]func(EnvironmentKey)
	next     int
}

func (c *activityCatalog) GetEnvironment(context.Context, EnvironmentSnapshot) (*environmentpb.EnvironmentDescriptor, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.down == dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_DELETED {
		return nil, false, nil
	}
	environment := &environmentpb.EnvironmentDescriptor{
		Name: c.environment.Name, Uid: c.environment.UID,
		ObservedState: &environmentpb.EnvironmentObservedState{OperatingMode: environmentpb.OperatingMode_OPERATING_MODE_RUNNING},
	}
	if c.down == dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_SUSPENDED {
		environment.ObservedState.OperatingMode = environmentpb.OperatingMode_OPERATING_MODE_SUSPENDED
		environment.ObservedState.StopStage = string(observedstate.StopStageStopped)
	}
	return environment, true, nil
}

func (c *activityCatalog) WatchEnvironments(enqueue func(EnvironmentKey)) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.next
	c.next++
	if c.handlers == nil {
		c.handlers = map[int]func(EnvironmentKey){}
	}
	c.handlers[id] = enqueue
	return func() { c.mu.Lock(); delete(c.handlers, id); c.mu.Unlock() }, nil
}

func (c *activityCatalog) setDown(cause dispatcherpb.SessionActivity_EnvironmentDown_Cause) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.down = cause
	for _, handler := range c.handlers {
		handler(EnvironmentKey{Name: c.environment.Name, UID: c.environment.UID})
	}
}

type (
	activityFrame struct {
		frame *harnesshostpb.WatchSessionsResponse
		done  chan error
	}
	activityCall struct {
		apply      func(*harnesshostpb.WatchSessionsResponse) error
		frames     chan activityFrame
		disconnect chan struct{}
		ended      chan struct{}
	}
)
type activityClient struct{ calls chan *activityCall }

func (c *activityClient) WatchActivity(ctx context.Context, _ EnvironmentSnapshot, apply func(*harnesshostpb.WatchSessionsResponse) error) error {
	call := &activityCall{apply: apply, frames: make(chan activityFrame), disconnect: make(chan struct{}), ended: make(chan struct{})}
	defer close(call.ended)
	select {
	case c.calls <- call:
	case <-ctx.Done():
		return ctx.Err()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-call.disconnect:
			return io.EOF
		case request := <-call.frames:
			err := apply(request.frame)
			request.done <- err
			if err != nil {
				return err
			}
		}
	}
}

func nextActivityCall(t *testing.T, c *activityClient) *activityCall {
	t.Helper()
	select {
	case call := <-c.calls:
		return call
	case <-time.After(10 * time.Second):
		t.Fatal("no HarnessHost watch started")
		return nil
	}
}

func sendActivity(t *testing.T, call *activityCall, session *harnesshostpb.Session) {
	t.Helper()
	frame := &harnesshostpb.WatchSessionsResponse{Update: &harnesshostpb.WatchSessionsResponse_CaughtUp{CaughtUp: &harnesshostpb.CaughtUp{}}}
	if session != nil {
		frame.Update = &harnesshostpb.WatchSessionsResponse_Upsert{Upsert: session}
	}
	done := make(chan error, 1)
	select {
	case call.frames <- activityFrame{frame, done}:
	case <-time.After(10 * time.Second):
		t.Fatal("watch did not receive frame")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("watch did not apply frame")
	}
}

func TestHostActivityObserverCatchupReconnectAndLifecycle(t *testing.T) {
	store, url := testStoreWithURL(t, 5)
	ctx := admitted(t)
	uid, id := uuid.NewString(), uuid.NewString()
	if _, err := createSession(store, ctx, id, "activity-observer", uid, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	hub := sessionWatchHub(t, url, "activity-observer-"+uuid.NewString())
	watch := startSessionWatch(t, sessionWatchService(store, hub), ctx, "")
	if receiveSessionWatchFrame(t, watch).GetSession().GetStatus().GetActivity().GetUnknown().GetReason() != dispatcherpb.SessionActivity_Unknown_REASON_NOT_YET_OBSERVED {
		t.Fatal("new Session is not unknown")
	}
	receiveCaughtUp(t, watch)
	catalog := &activityCatalog{testCatalog: testCatalog{environment: EnvironmentSnapshot{Name: "activity-observer", Namespace: "test", UID: uid}}}
	client := &activityClient{calls: make(chan *activityCall, 8)}
	observers, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() {
			observer := &HostActivityObserver{Store: store, Catalog: catalog, Client: client, Hub: hub, Namespace: "test"}
			if err := observer.Run(observers); err != nil && observers.Err() == nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(func() { cancel(); workers.Wait() })
	first := nextActivityCall(t, client)
	busy := hostSession(id, true)
	busy.ActiveTurnId = uuid.NewString()
	sendActivity(t, first, busy)
	row, err := store.GetSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if row.Activity != nil {
		t.Fatal("published snapshot before CaughtUp")
	}
	sendActivity(t, first, nil)
	if got := receiveSessionWatchFrame(t, watch).GetSession().GetStatus().GetActivity().GetObserved(); got.GetActiveTurnId() != busy.ActiveTurnId {
		t.Fatalf("observed %v", got)
	}
	select {
	case <-client.calls:
		t.Fatal("two replicas watch one live Sandbox")
	default:
	}
	close(first.disconnect)
	if got := receiveSessionWatchFrame(t, watch).GetSession().GetStatus().GetActivity().GetUnknown().GetReason(); got != dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST {
		t.Fatalf("disconnect reason %s", got)
	}
	second := nextActivityCall(t, client)
	sendActivity(t, second, hostSession(id, false))
	sendActivity(t, second, nil)
	if got := receiveSessionWatchFrame(t, watch).GetSession().GetStatus().GetActivity().GetObserved().GetEnvironmentHosted().GetHarness().GetState(); got != harnesshostpb.HarnessAttachment_STATE_DETACHED {
		t.Fatalf("reconnected state %s", got)
	}
	// Replaying a callback retained by a dead stream cannot overwrite the new observation.
	if err := first.apply(&harnesshostpb.WatchSessionsResponse{Update: &harnesshostpb.WatchSessionsResponse_Upsert{Upsert: busy}}); err != nil {
		t.Fatal(err)
	}
	if err := first.apply(&harnesshostpb.WatchSessionsResponse{Update: &harnesshostpb.WatchSessionsResponse_CaughtUp{CaughtUp: &harnesshostpb.CaughtUp{}}}); err == nil {
		t.Fatal("stale callback committed")
	}
	catalog.setDown(dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_SUSPENDED)
	for {
		activity := receiveSessionWatchFrame(t, watch).GetSession().GetStatus().GetActivity()
		if activity.GetEnvironmentDown().GetCause() == dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_SUSPENDED {
			break
		}
		if activity.GetUnknown().GetReason() != dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST {
			t.Fatalf("unexpected suspend transition %v", activity)
		}
	}
	createdWhileSuspended := uuid.NewString()
	if _, err := createSession(store, ctx, createdWhileSuspended, "activity-observer", uid, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	for {
		session := receiveSessionWatchFrame(t, watch).GetSession()
		if session.GetSessionId() == createdWhileSuspended && session.GetStatus().GetActivity().GetEnvironmentDown().GetCause() == dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_SUSPENDED {
			break
		}
	}
	catalog.setDown(dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_DELETED)
	for {
		activity := receiveSessionWatchFrame(t, watch).GetSession().GetStatus().GetActivity()
		if activity.GetEnvironmentDown().GetCause() == dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_DELETED {
			break
		}
		if activity.GetUnknown().GetReason() != dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST {
			t.Fatalf("unexpected delete transition %v", activity)
		}
	}
}

func TestHostActivityObserverRetriesFailedScan(t *testing.T) {
	queueStore, url := testStoreWithURL(t, 5)
	ctx := admitted(t)
	uid, id := uuid.NewString(), uuid.NewString()
	if _, err := createSession(queueStore, ctx, id, "activity-scan-retry", uid, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	// Block the initial scan on a table lock, then cancel it: a transient DB error.
	lock, err := queueStore.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback() }()
	if _, err := lock.ExecContext(ctx, `LOCK TABLE session IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	db := postgres.Open(t, url)
	db.SetMaxOpenConns(1)
	observerPID := postgres.BackendPID(t, ctx, db)
	catalog := &activityCatalog{testCatalog: testCatalog{environment: EnvironmentSnapshot{Name: "activity-scan-retry", Namespace: "test", UID: uid}}}
	client := &activityClient{calls: make(chan *activityCall, 8)}
	observer := &HostActivityObserver{Store: store.NewIsolatedStoreForTest(db, 5), Catalog: catalog, Client: client, Hub: sessionWatchHub(t, url, "activity-scan-retry-"+uuid.NewString()), Namespace: "test"}
	observers, cancel := context.WithCancel(t.Context())
	var runErr error
	stopped := make(chan struct{})
	go func() { defer close(stopped); runErr = observer.Run(observers) }()
	t.Cleanup(func() { cancel(); <-stopped })
	postgres.WaitForBlocker(t, ctx, queueStore.DB, observerPID, postgres.BackendPID(t, ctx, lock))
	if _, err := lock.ExecContext(ctx, `SELECT pg_cancel_backend($1)`, observerPID); err != nil {
		t.Fatal(err)
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	select {
	case call := <-client.calls:
		close(call.disconnect)
	case <-stopped:
		t.Fatalf("observer stopped after a transient scan error: %v", runErr)
	case <-time.After(10 * time.Second):
		t.Fatal("failed scan was not retried")
	}
}
