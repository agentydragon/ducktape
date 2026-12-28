package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/wake"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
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
// Sandboxes in namespace.
func identityWakeKey(namespace, name, uid string) wake.WakeBudgetKey {
	return wake.WakeBudgetKey{Namespace: namespace, Name: name, UID: uid}
}

// reserveWakeAttemptAsPreviousWriter reproduces the SQL shape deployed before
// caller_uid existed: namespace/name locking, all-UID reads, and an INSERT that
// relies on the migration's empty-UID default.
func reserveWakeAttemptAsPreviousWriter(
	ctx context.Context,
	store *Store,
	caller wake.WakeBudgetKey,
	environmentUID string,
	generation int64,
) (time.Duration, error) {
	var retryAfter time.Duration
	err := store.transaction(ctx, func(tx *sql.Tx, _ *sqlcdb.Queries) error {
		_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`,
			"dispatcher-wake:"+caller.Namespace+":"+caller.Name)
		if err != nil {
			return err
		}
		var now time.Time
		if err := tx.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
			return err
		}
		windowStart := now.Add(-WakeWindow)
		if _, err := tx.ExecContext(ctx, "DELETE FROM wake_attempt WHERE attempted_at <= $1", windowStart); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM wake_attempt
			WHERE caller_namespace=$1 AND caller_name=$2 AND sandbox_uid=$3 AND wake_generation=$4)`,
			caller.Namespace, caller.Name, environmentUID, generation).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		var count int
		var oldest sql.NullTime
		if err := tx.QueryRowContext(ctx, `SELECT count(*),min(attempted_at) FROM wake_attempt
			WHERE caller_namespace=$1 AND caller_name=$2 AND attempted_at>$3`,
			caller.Namespace, caller.Name, windowStart).Scan(&count, &oldest); err != nil {
			return err
		}
		if count >= WakeLimit {
			if !oldest.Valid {
				return errors.New("wake budget full without attempt")
			}
			retryAfter = oldest.Time.Add(WakeWindow).Sub(now)
			if retryAfter < time.Millisecond {
				retryAfter = time.Millisecond
			}
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO wake_attempt
			(caller_namespace,caller_name,sandbox_uid,wake_generation,attempted_at)
			VALUES ($1,$2,$3,$4,$5)`, caller.Namespace, caller.Name, environmentUID, generation, now)
		return err
	})
	return retryAfter, err
}

func assertWakeAttemptCount(t *testing.T, store *Store, caller wake.WakeBudgetKey, environmentUID string, want int) {
	t.Helper()
	var count int
	if err := store.DB.QueryRow(`SELECT count(*) FROM wake_attempt
		WHERE caller_namespace=$1 AND caller_name=$2 AND sandbox_uid=$3`,
		caller.Namespace, caller.Name, environmentUID).Scan(&count); err != nil {
		t.Fatal("count wake attempts:", err)
	}
	if count != want {
		t.Fatalf("wake attempt count for %s/%s sandbox %s = %d, want %d", caller.Namespace, caller.Name, environmentUID, count, want)
	}
}

func storeDispatchFilter(session string, ids ...string) *dispatcherpb.DispatchFilter {
	return &dispatcherpb.DispatchFilter{Scope: &dispatcherpb.DispatchFilter_SessionId{SessionId: session}, CommandIds: ids}
}
