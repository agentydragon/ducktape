package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/wake"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	"github.com/google/uuid"
)

func TestCustomWakeBudgetAcrossReplicas(t *testing.T) {
	ctx := t.Context()
	first, url := testStoreWithURL(t, 3)
	second, _ := connectStore(t, ctx, url)
	first.wakePolicy = WakePolicy{AttemptsPerCaller: 2, Window: 3 * time.Minute, Deadline: 30 * time.Second}
	second.wakePolicy = first.wakePolicy
	caller := identityWakeKey("uid")
	target := uuid.NewString()
	reserve := func(s *Store, generation int64) time.Duration {
		t.Helper()
		wait, err := s.ReserveWakeAttempt(ctx, caller, target, generation)
		if err != nil {
			t.Fatal(err)
		}
		return wait
	}
	if reserve(first, 1) != 0 {
		t.Fatal("first reservation was delayed")
	}
	// The same Identity retains its attempts even when the legacy routing fields change.
	if _, err := first.DB.ExecContext(ctx, "UPDATE identity_wake_reservation SET caller_namespace='old', caller_name='name' WHERE environment_uid=$1", target); err != nil {
		t.Fatal(err)
	}
	if reserve(second, 2) != 0 || reserve(second, 1) != 0 {
		t.Fatal("two generations and a duplicate should fit the shared budget")
	}
	// Older than the pre-roll window but still charged against the configured one.
	if _, err := first.DB.ExecContext(ctx, `UPDATE identity_wake_reservation SET attempted_at = clock_timestamp() - interval '100 seconds'
		WHERE environment_uid = $1 AND wake_generation = 1`, target); err != nil {
		t.Fatal(err)
	}
	if wait := reserve(second, 3); wait < 75*time.Second || wait > 80*time.Second {
		t.Fatalf("retry delay = %v, want about 80s from the oldest reservation", wait)
	}
	if _, err := first.DB.ExecContext(ctx, `UPDATE identity_wake_reservation SET attempted_at = clock_timestamp() - interval '181 seconds'
		WHERE environment_uid = $1 AND wake_generation = 1`, target); err != nil {
		t.Fatal(err)
	}
	if wait := reserve(first, 3); wait != 0 {
		t.Fatalf("retry after expiry delayed by %v", wait)
	}
}

func TestWakeBudgetRejectsMissingUID(t *testing.T) {
	store := testStore(t, 3)
	if _, err := store.ReserveWakeAttempt(context.Background(), identityWakeKey(""),
		"00000000-0000-4000-8000-000000000093", 1); err == nil {
		t.Fatal("wake reservation accepted an identity without a UID")
	}
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO identity_wake_reservation
		(caller_namespace, caller_name, caller_uid, environment_uid, wake_generation, attempted_at)
		VALUES ('test', 'caller', '', gen_random_uuid(), 1, now())`); err == nil {
		t.Fatal("database accepted a wake attempt without a caller UID")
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
	if wait, err := store.ReserveWakeAttempt(t.Context(), identityWakeKey("test-wake-identity-uid"), target, 1); err != nil || wait != 0 {
		t.Fatalf("Identity budget: %s %v", wait, err)
	}
	if _, err := store.DB.ExecContext(t.Context(), `UPDATE service_wake_reservation
		SET attempted_at=clock_timestamp() - make_interval(secs => $3)
		WHERE service_spiffe_id=$1 AND environment_uid=$2 AND wake_generation=1`,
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
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s, url := testStoreWithURL(t, 3)
	writer, pid := connectStore(t, ctx, url)
	budget := NewStore(writer.DB, 3, testWakePolicy)
	key := identityWakeKey("caller-uid")
	uid := uuid.NewString()
	createSharedEnvironment(t, s, uid)
	postgres.Exec(t, s.DB, `INSERT INTO environment_records.environment_spec VALUES ($1,NULL)`, uid)
	if delay, err := budget.ReserveWakeAttempt(ctx, key, uid, 1); err != nil || delay != 0 {
		t.Fatalf("live target %v: %v", delay, err)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	blocker := postgres.BackendPID(t, ctx, tx)
	if _, err := tx.ExecContext(ctx, `SELECT uid FROM environment_records.environment_record WHERE uid=$1 FOR UPDATE`, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM environment_records.environment_spec WHERE environment_uid=$1`, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO environment_records.environment_spec VALUES ($1,now())`, uid); err != nil {
		t.Fatal(err)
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
	if err := s.DB.QueryRowContext(ctx, "SELECT count(*) FROM identity_wake_reservation WHERE environment_uid=$1", uid).Scan(&n); err != nil || n != 1 {
		t.Fatalf("attempts=%d: %v", n, err)
	}
}
