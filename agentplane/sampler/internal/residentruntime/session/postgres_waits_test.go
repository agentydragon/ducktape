package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestPostgresFixtureRecordsBlockingRelation(t *testing.T) {
	dsn := integrationDatabase.Clone(t)
	db := postgres.Open(t, dsn)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	postgres.Exec(t, db, `CREATE TABLE fixture_wait_relation (id integer)`)

	held, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback()
	if _, err := held.ExecContext(ctx, `LOCK TABLE fixture_wait_relation IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	blocker := postgres.BackendPID(t, ctx, held)
	blockedConn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blockedConn.Close()
	blocked := postgres.BackendPID(t, ctx, blockedConn)
	done := make(chan error, 1)
	waitCtx, stopRead := context.WithCancel(ctx)
	defer stopRead()
	go func() {
		var count int
		done <- blockedConn.QueryRowContext(waitCtx, `SELECT count(*) FROM fixture_wait_relation`).Scan(&count)
	}()

	postgres.WaitForBlocker(t, ctx, db, blocked, blocker)
	outputs := t.TempDir()
	t.Setenv("TEST_UNDECLARED_OUTPUTS_DIR", outputs)
	integrationDatabase.DumpWaitSnapshot(t, "fixture")
	if err := held.Rollback(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	var snapshot struct {
		Activity []struct {
			PID          int
			WaitType     string `json:"wait_event_type"`
			WaitEvent    string `json:"wait_event"`
			BlockingPIDs []int  `json:"blocking_pids"`
		} `json:"pg_stat_activity"`
		Locks []struct {
			PID      int
			LockType string
			Mode     string
			Granted  bool
		} `json:"pg_locks"`
	}
	data, err := os.ReadFile(filepath.Join(outputs, t.Name()+"-fixture-pg-waits.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	sawWait, sawGrant, sawQueue := false, false, false
	for _, row := range snapshot.Activity {
		if row.PID == blocked && row.WaitType == "Lock" && row.WaitEvent == "relation" {
			for _, pid := range row.BlockingPIDs {
				sawWait = sawWait || pid == blocker
			}
		}
	}
	for _, row := range snapshot.Locks {
		if row.LockType != "relation" {
			continue
		}
		sawGrant = sawGrant || row.PID == blocker && row.Mode == "AccessExclusiveLock" && row.Granted
		sawQueue = sawQueue || row.PID == blocked && row.Mode == "AccessShareLock" && !row.Granted
	}
	if !sawWait || !sawGrant || !sawQueue {
		t.Fatalf("snapshot missed the blocking relation: wait=%t exclusive grant=%t share queued=%t", sawWait, sawGrant, sawQueue)
	}
}
