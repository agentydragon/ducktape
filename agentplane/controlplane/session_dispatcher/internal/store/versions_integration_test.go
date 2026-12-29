package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestDispatchVersionsCaptureOldWriterUpdates(t *testing.T) {
	ctx := context.Background()
	queue := testStore(t, 4)
	commandID := "test-version-old-writer-update"
	const sessionID = "test-version-old-writer-session"
	if _, err := enqueueWithSession(t, queue, ctx, sessionID, "test-version-old-writer-environment", environmentUID, input(commandID, "test-input")); err != nil {
		t.Fatal(err)
	}
	initial := dispatchVersion(t, queue.DB, commandID)
	if initial <= 0 {
		t.Fatalf("inserted dispatch version = %d, want positive", initial)
	}
	if _, err := queue.DB.ExecContext(ctx, "UPDATE dispatch_record SET reason='test-old-shaped-update' WHERE command_id=$1", commandID); err != nil {
		t.Fatal("old-shaped update:", err)
	}
	updated := dispatchVersion(t, queue.DB, commandID)
	if updated <= initial {
		t.Fatalf("updated dispatch version = %d, initial version = %d", updated, initial)
	}
}

func TestDispatchVersionCheckpointWaitsForEarlierSequenceWriter(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	queue := testStore(t, 2)
	txFirst, err := queue.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer txFirst.Rollback()
	firstPID := postgres.BackendPID(t, ctx, txFirst)
	firstVersion := insertVersionTestDispatch(t, ctx, txFirst, "test-version-order-first")

	txSecond, err := queue.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer txSecond.Rollback()
	var secondVersion int64
	if err := txSecond.QueryRowContext(ctx, "INSERT INTO dispatch_record (command_id,session_id,environment_name,environment_uid,operation_value,command,state_value,created_at,updated_at) VALUES ('test-version-order-second','test-version-order-session','test-version-order-environment','00000000-0000-4000-8000-000000000094',$1,decode('0801','hex'),$2,now(),now()) RETURNING version", commandpb.Operation_OPERATION_SUBMIT_INPUT, QueueState).Scan(&secondVersion); err != nil {
		txSecond.Rollback()
		t.Fatal("insert later sequence writer:", err)
	}
	if err := txSecond.Commit(); err != nil {
		t.Fatal("commit later sequence writer:", err)
	}
	if firstVersion >= secondVersion {
		t.Fatalf("sequence versions = %d then %d, want allocation order before reverse commit order", firstVersion, secondVersion)
	}

	var naiveCheckpoint int64
	if err := queue.DB.QueryRowContext(ctx, "SELECT max(version) FROM dispatch_record").Scan(&naiveCheckpoint); err != nil {
		t.Fatal("read naive checkpoint:", err)
	}
	if naiveCheckpoint != secondVersion {
		t.Fatalf("naive checkpoint = %d, want visible committed maximum %d", naiveCheckpoint, secondVersion)
	}
	if rowsAtOrBelowVersion(t, ctx, queue.DB, naiveCheckpoint) != 1 {
		t.Fatal("uncommitted lower version was visible to the naive checkpoint")
	}

	checkpointTx, err := queue.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer checkpointTx.Rollback()
	checkpointPID := postgres.BackendPID(t, ctx, checkpointTx)
	locked := make(chan error, 1)
	go func() {
		_, err := checkpointTx.ExecContext(ctx, "LOCK TABLE dispatch_record IN SHARE MODE")
		locked <- err
	}()
	postgres.WaitForBlocker(t, ctx, queue.DB, checkpointPID, firstPID)
	if err := txFirst.Commit(); err != nil {
		t.Fatal("commit earlier sequence writer:", err)
	}
	if err := <-locked; err != nil {
		t.Fatal("acquire stable checkpoint table lock:", err)
	}
	var stableCheckpoint int64
	if err := checkpointTx.QueryRowContext(ctx, "SELECT GREATEST(COALESCE((SELECT max(version) FROM dispatch_record),0),COALESCE((SELECT pruned_through FROM dispatch_watch_retention WHERE singleton),0))").Scan(&stableCheckpoint); err != nil {
		t.Fatal("read stable checkpoint:", err)
	}
	if stableCheckpoint != secondVersion || rowsAtOrBelowVersion(t, ctx, checkpointTx, stableCheckpoint) != 2 {
		t.Fatalf("stable checkpoint %d covers %d rows, want both versions through %d", stableCheckpoint, rowsAtOrBelowVersion(t, ctx, checkpointTx, stableCheckpoint), secondVersion)
	}
}

func dispatchVersion(t *testing.T, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, commandID string,
) int64 {
	t.Helper()
	var version int64
	if err := db.QueryRowContext(t.Context(), "SELECT version FROM dispatch_record WHERE command_id=$1", commandID).Scan(&version); err != nil {
		t.Fatal(err)
	}
	return version
}

func insertVersionTestDispatch(t *testing.T, ctx context.Context, tx *sql.Tx, commandID string) int64 {
	t.Helper()
	var version int64
	err := tx.QueryRowContext(ctx, "INSERT INTO dispatch_record (command_id,session_id,environment_name,environment_uid,operation_value,command,state_value,created_at,updated_at) VALUES ($3,'test-version-order-session','test-version-order-environment','00000000-0000-4000-8000-000000000094',$1,decode('0801','hex'),$2,now(),now()) RETURNING version", commandpb.Operation_OPERATION_SUBMIT_INPUT, QueueState, commandID).Scan(&version)
	if err != nil {
		t.Fatal("insert ordered test dispatch:", err)
	}
	return version
}

func rowsAtOrBelowVersion(t *testing.T, ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, version int64,
) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM dispatch_record WHERE version <= $1", version).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}
