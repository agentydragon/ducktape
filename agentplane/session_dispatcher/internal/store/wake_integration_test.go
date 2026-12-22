package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/wake"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	"github.com/google/uuid"
)

func TestMixedVersionWakeWritersShareCapAndGenerationDedup(t *testing.T) {
	ctx := t.Context()
	store := testStore(t, 3)
	caller := identityWakeKey("wake-budget-mixed-version", "shared-cap", "current-uid")
	const uid = "00000000-0000-4000-8000-000000000091"

	for generation := int64(1); generation <= WakeLimit; generation++ {
		var wait time.Duration
		var err error
		if generation%2 == 1 {
			wait, err = reserveWakeAttemptAsPreviousWriter(ctx, store, caller, uid, generation)
		} else {
			wait, err = store.ReserveWakeAttempt(ctx, caller, uid, generation)
		}
		if err != nil || wait != 0 {
			t.Fatalf("mixed writer reservation %d: wait=%s error=%v", generation, wait, err)
		}
		// Retry across versions while there is room and again at the cap.
		if generation == 2 || generation == WakeLimit {
			if wait, err := reserveWakeAttemptAsPreviousWriter(ctx, store, caller, uid, 2); err != nil || wait != 0 {
				t.Fatalf("previous writer did not deduplicate current row with %d slots taken: %s %v", generation, wait, err)
			}
			if wait, err := store.ReserveWakeAttempt(ctx, caller, uid, 1); err != nil || wait != 0 {
				t.Fatalf("current writer did not deduplicate legacy row with %d slots taken: %s %v", generation, wait, err)
			}
		}
	}
	if wait, err := store.ReserveWakeAttempt(ctx, caller, uid, WakeLimit+1); err != nil || wait == 0 {
		t.Fatalf("current writer did not count legacy rows: wait=%s error=%v", wait, err)
	}
	var total, legacy, current int
	if err := store.DB.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE caller_uid=''),
		count(*) FILTER (WHERE caller_uid=$3) FROM wake_attempt
		WHERE caller_namespace=$1 AND caller_name=$2 AND sandbox_uid=$4`,
		caller.Namespace, caller.Name, caller.UID, uid).Scan(&total, &legacy, &current); err != nil {
		t.Fatal("count mixed-version wake rows:", err)
	}
	if total != WakeLimit || legacy != WakeLimit/2 || current != WakeLimit/2 {
		t.Fatalf("mixed-version wake rows: total=%d legacy=%d current=%d", total, legacy, current)
	}
}

func TestWakeBudgetRejectsMissingUID(t *testing.T) {
	store := testStore(t, 3)
	if _, err := store.ReserveWakeAttempt(context.Background(), identityWakeKey("test-wake-namespace", "test-missing-uid", ""),
		"00000000-0000-4000-8000-000000000093", 1); err == nil {
		t.Fatal("wake reservation accepted an identity without a UID")
	}
}

func TestServiceWakeBudgetDoesNotSpendIdentityOrOtherServiceBudget(t *testing.T) {
	store := testStore(t, 10)
	target := uuid.NewString()
	key := wake.WakeBudgetKey{ServiceSPIFFEID: peertls.GitHubObserverURI}
	for generation := int64(1); generation <= WakeLimit; generation++ {
		if wait, err := store.ReserveWakeAttempt(t.Context(), key, target, generation); err != nil || wait != 0 {
			t.Fatalf("reserve %d: %s %v", generation, wait, err)
		}
	}
	if wait, err := store.ReserveWakeAttempt(t.Context(), key, target, WakeLimit+1); err != nil || wait <= 0 {
		t.Fatalf("service limit: %s %v", wait, err)
	}
	if wait, err := store.ReserveWakeAttempt(t.Context(), key, target, 1); err != nil || wait != 0 {
		t.Fatalf("retry: %s %v", wait, err)
	}
	if wait, err := store.ReserveWakeAttempt(t.Context(), wake.WakeBudgetKey{ServiceSPIFFEID: peertls.AppURI}, target, 1); err != nil || wait != 0 {
		t.Fatalf("other service: %s %v", wait, err)
	}
	if wait, err := store.ReserveWakeAttempt(t.Context(), identityWakeKey("test-wake-namespace", "test-wake-identity", "test-wake-identity-uid"), target, 1); err != nil || wait != 0 {
		t.Fatalf("Identity budget: %s %v", wait, err)
	}
	if _, err := store.DB.ExecContext(t.Context(), `UPDATE service_wake_attempt
		SET attempted_at=clock_timestamp() - make_interval(secs => $3)
		WHERE service_spiffe_id=$1 AND sandbox_uid=$2 AND wake_generation=1`,
		key.ServiceSPIFFEID, target, 2*WakeWindow.Seconds()); err != nil {
		t.Fatal(err)
	}
	if wait, err := store.ReserveWakeAttempt(t.Context(), key, target, 1); err != nil || wait != 0 {
		t.Fatalf("reuse expired generation: %s %v", wait, err)
	}
	if wait, err := store.ReserveWakeAttempt(t.Context(), key, target, WakeLimit+1); err != nil || wait <= 0 {
		t.Fatalf("expired generation did not consume a fresh slot: %s %v", wait, err)
	}
}

func TestSharedWakeReservationWaitsForTeardown(t *testing.T) {
	for _, mode := range []string{"legacy-schema", "legacy-writer", "typed-writer"} {
		t.Run(mode, func(t *testing.T) { checkSharedWakeTeardown(t, mode) })
	}
}

func checkSharedWakeTeardown(t *testing.T, mode string) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, url := testStoreWithURL(t, 3)
	writer, pid := connectStore(t, ctx, url)
	budget := SharedWakeBudget{Store: writer}
	key := identityWakeKey("test", "caller", "caller-uid")
	uid := uuid.NewString()
	if _, err := s.DB.ExecContext(ctx, `CREATE SCHEMA environment_records;
 CREATE TABLE environment_records.sandbox_record(uid uuid PRIMARY KEY,object json NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO environment_records.sandbox_record VALUES ($1,'{"metadata":{"deletionTimestamp":null},"spec":{"payload":"\u0000\ud800"}}')`, uid); err != nil {
		t.Fatal(err)
	}
	if mode != "legacy-schema" {
		postgres.Exec(t, s.DB, `CREATE TABLE environment_records.environment_spec(environment_uid uuid PRIMARY KEY, delete_requested_at timestamptz)`)
		postgres.Exec(t, s.DB, `INSERT INTO environment_records.environment_spec VALUES($1,NULL)`, uid)
	}
	if delay, err := budget.ReserveWakeAttempt(ctx, key, uid, 1); err != nil || delay != 0 {
		t.Fatalf("live target %v: %v", delay, err)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	blocker := postgres.BackendPID(t, ctx, tx)
	if mode == "typed-writer" {
		// Leave the old JSON live so an accidental fallback will admit the wake.
		if _, err := tx.ExecContext(ctx, `UPDATE environment_records.sandbox_record SET object=object WHERE uid=$1`, uid); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE environment_records.environment_spec SET delete_requested_at=now() WHERE environment_uid=$1`, uid); err != nil {
			t.Fatal(err)
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE environment_records.sandbox_record SET object='{"metadata":{"deletionTimestamp":"2026-01-01T00:00:00Z"}}' WHERE uid=$1`, uid); err != nil {
			t.Fatal(err)
		}
		if mode == "legacy-writer" {
			// Match the expansion trigger: legacy updates invalidate the projection.
			if _, err := tx.ExecContext(ctx, `DELETE FROM environment_records.environment_spec WHERE environment_uid=$1`, uid); err != nil {
				t.Fatal(err)
			}
		}
	}
	done := make(chan error, 1)
	go func() {
		_, err := budget.ReserveWakeAttempt(ctx, key, uid, 2)
		done <- err
	}()
	postgres.WaitForBlocker(t, ctx, s.DB, pid, blocker)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, wake.ErrTargetGone) {
		t.Fatalf("reservation after teardown: %v", err)
	}
	var n int
	if err := s.DB.QueryRowContext(ctx, "SELECT count(*) FROM wake_attempt WHERE sandbox_uid=$1", uid).Scan(&n); err != nil || n != 1 {
		t.Fatalf("attempts=%d: %v", n, err)
	}
}
