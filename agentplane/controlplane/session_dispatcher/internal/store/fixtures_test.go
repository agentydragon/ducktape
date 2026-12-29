package store

import (
	"context"
	"errors"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/wake"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

const (
	WakeLimit    = 10
	WakeWindow   = time.Minute
	WakeDeadline = 10 * time.Minute
)

var testWakePolicy = WakePolicy{AttemptsPerCaller: WakeLimit, Window: WakeWindow, Deadline: WakeDeadline}

const environmentUID = "00000000-0000-4000-8000-000000000001"

func testStore(t *testing.T, cap int) *Store {
	t.Helper()
	store, _ := testStoreWithURL(t, cap)
	return store
}

func testStoreWithURL(t *testing.T, cap int) (*Store, string) {
	t.Helper()
	databaseURL := integrationDatabase.Clone(t)
	db := postgres.Open(t, databaseURL)
	return NewIsolatedStoreForTest(db, cap), databaseURL
}

// connectStore opens a Store with queue capacity 3, the main store's in every test that calls it, on
// its own single connection to databaseURL, and returns it with that connection's backend PID.
func connectStore(t *testing.T, ctx context.Context, databaseURL string) (*Store, int) {
	t.Helper()
	db := postgres.Open(t, databaseURL)
	db.SetMaxOpenConns(1)
	return NewIsolatedStoreForTest(db, 3), postgres.BackendPID(t, ctx, db)
}

func claimSessionOwner(t *testing.T, store *Store, sessionID string) SessionOwner {
	t.Helper()
	owner, err := store.AcquireSessionLease(t.Context(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.ReleaseSessionLease(context.Background(), *owner); err != nil {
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
func enqueueWithSession(t *testing.T, store *Store, ctx context.Context, sessionID, environmentName, environmentUID string, command *commandpb.Command) (*Dispatch, error) {
	t.Helper()
	if _, err := store.GetSession(ctx, sessionID); errors.Is(err, ErrNotFound) {
		if _, err := createSession(store, ctx, sessionID, environmentName, environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
			return nil, err
		}
		if _, err := store.DB.ExecContext(ctx, "UPDATE session SET state_value=$2 WHERE session_id=$1", sessionID, SessionAcceptedState); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return store.Enqueue(ctx, sessionID, environmentName, environmentUID, command, testStoreCaller())
}

// identityWakeKey is the budget key the lifecycle manager derives for an Identity caller of
// Environments in namespace.
func identityWakeKey(namespace, name, uid string) wake.WakeBudgetKey {
	return wake.WakeBudgetKey{Namespace: namespace, Name: name, UID: uid}
}

func storeDispatchFilter(session string, ids ...string) *dispatcherpb.DispatchFilter {
	return &dispatcherpb.DispatchFilter{Scope: &dispatcherpb.DispatchFilter_SessionId{SessionId: session}, CommandIds: ids}
}
