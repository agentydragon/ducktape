package store

import (
	"context"
	"errors"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func expireSessionLease(t *testing.T, store *Store, owner SessionOwner) {
	t.Helper()
	if _, err := store.DB.ExecContext(t.Context(), `UPDATE session_delivery_lease
		SET expires_at=clock_timestamp()-interval '1 second' WHERE session_id=$1 AND holder=$2`, owner.SessionID, owner.Holder); err != nil {
		t.Fatal(err)
	}
}

func TestCleanupLocksMissingSessionLease(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	store, databaseURL := testStoreWithURL(t, 3)
	row, err := enqueueWithSession(t, store, ctx, "test-cleanup-no-lease-session", "test-cleanup-environment", environmentUID, input("test-cleanup-command", "test input"))
	if err != nil {
		t.Fatal(err)
	}
	deleter, deleterPID := connectStore(t, ctx, databaseURL)
	acquirer, acquirerPID := connectStore(t, ctx, databaseURL)
	gate, err := store.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback()
	var gatePID int
	if err := gate.QueryRowContext(ctx, `SELECT pg_backend_pid() FROM dispatch_record WHERE command_id=$1 FOR UPDATE`, row.CommandID).Scan(&gatePID); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	go func() {
		deleted <- deleter.EndEnvironment(ctx, environmentUID)
	}()
	postgres.WaitForBlocker(t, ctx, store.DB, deleterPID, gatePID)
	type acquisitionResult struct {
		owner *SessionOwner
		err   error
	}
	acquired := make(chan acquisitionResult, 1)
	go func() {
		owner, err := acquirer.AcquireSessionLease(ctx, row.SessionID)
		acquired <- acquisitionResult{owner, err}
	}()
	// Cleanup has created and locked the previously missing lease before waiting
	// on the dispatch row. A concurrent acquisition must wait on it too.
	postgres.WaitForBlocker(t, ctx, store.DB, acquirerPID, deleterPID)
	if err := gate.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	var state dispatcherpb.DeliveryState
	if err := store.DB.QueryRowContext(ctx, "SELECT state_value FROM dispatch_record WHERE command_id=$1", row.CommandID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != QueueState {
		t.Fatalf("unsent cleanup state = %s, want %s", state, QueueState)
	}
	successor := <-acquired
	if successor.err != nil || successor.owner == nil {
		t.Fatalf("acquire after cleanup: %v %v", successor.owner, successor.err)
	}
	defer store.ReleaseSessionLease(context.Background(), *successor.owner)
	if marked, err := store.MarkDeliveryAttempt(ctx, row.CommandID, *successor.owner); err != nil || marked {
		t.Fatalf("cleanup permitted forwarding: %t %v", marked, err)
	}
}

func TestSessionLeaseExpiryFencesAttemptsSettlementAndRecovery(t *testing.T) {
	store := testStore(t, 3)
	ctx := t.Context()
	row, err := enqueueWithSession(t, store, ctx, "test-lease-session", "test-lease-environment", environmentUID, input("test-lease-command", "test input"))
	if err != nil {
		t.Fatal(err)
	}
	stale := claimSessionOwner(t, store, row.SessionID)
	if _, err := store.AcquireSessionLease(ctx, row.SessionID); !errors.As(err, new(*lease.HeldError)) {
		t.Fatalf("live lease did not refuse takeover: %v", err)
	}
	if err := store.RenewSessionLease(ctx, stale); err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.Settle(ctx, row.CommandID, stale, []dispatcherpb.DeliveryState{QueueState}, DeliveringState, "", nil); err != nil || claimed == nil {
		t.Fatalf("claim: %v %v", claimed, err)
	}
	if marked, err := store.MarkDeliveryAttempt(ctx, row.CommandID, stale); err != nil || !marked {
		t.Fatalf("mark: %t %v", marked, err)
	}
	expireSessionLease(t, store, stale)
	for _, takeover := range []bool{false, true} {
		if takeover {
			successor := claimSessionOwner(t, store, row.SessionID)
			if successor.Holder == stale.Holder {
				t.Fatal("takeover reused the fencing token")
			}
			if recovered, err := store.RecoverSession(ctx, successor); err != nil || !recovered {
				t.Fatalf("recover: %t %v", recovered, err)
			}
			if err := store.ReleaseSessionLease(ctx, stale); err != nil {
				t.Fatal(err)
			}
			if err := store.RenewSessionLease(ctx, successor); err != nil {
				t.Fatalf("stale release lost successor: %v", err)
			}
		}
		if err := store.RenewSessionLease(ctx, stale); !errors.Is(err, lease.ErrLost) {
			t.Fatalf("expired renewal: %v", err)
		}
		if marked, err := store.MarkDeliveryAttempt(ctx, row.CommandID, stale); err != nil || marked {
			t.Fatalf("expired holder marked: %t %v", marked, err)
		}
		if changed, err := store.Settle(ctx, row.CommandID, stale, []dispatcherpb.DeliveryState{QueueState, DeliveringState}, FailedState, "test stale settlement", nil); err != nil || changed != nil {
			t.Fatalf("expired holder settled: %v %v", changed, err)
		}
		if recovered, err := store.RecoverSession(ctx, stale); err != nil || recovered {
			t.Fatalf("expired holder recovered: %t %v", recovered, err)
		}
	}
	got, err := store.GetDispatch(ctx, row.CommandID)
	if err != nil || got.State != QueueState || got.Reason != "dispatcher_restarted" || !got.DeliveryAttempted {
		t.Fatalf("takeover did not requeue the dispatch with its attempt evidence: %v %v", got, err)
	}
}

func TestSessionLeaseHandoffRecoversOnlyOwnedSession(t *testing.T) {
	store := testStore(t, 3)
	ctx := t.Context()
	const recoveringID, siblingID = "test-recover-session", "test-live-session"
	var stale SessionOwner
	for _, id := range []string{recoveringID, siblingID} {
		if _, err := createSession(store, ctx, id, "test-shared-environment", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
			t.Fatal(err)
		}
		owner := claimSessionOwner(t, store, id)
		if row, err := store.SettleSession(ctx, id, owner, []dispatcherpb.SessionStatus_Materialization{SessionWaitingState}, SessionInProgressState, ""); err != nil || row == nil {
			t.Fatalf("claim Session: %v %v", row, err)
		}
		if id == recoveringID {
			stale = owner
		}
	}
	expireSessionLease(t, store, stale)
	successor := claimSessionOwner(t, store, recoveringID)
	if row, err := store.SettleSession(ctx, recoveringID, stale, []dispatcherpb.SessionStatus_Materialization{SessionInProgressState}, SessionAcceptedState, "stale"); err != nil || row != nil {
		t.Fatalf("stale holder settled after lease handoff: %v %v", row, err)
	}
	if recovered, err := store.RecoverSession(ctx, successor); err != nil || !recovered {
		t.Fatalf("recover: %t %v", recovered, err)
	}
	if row, err := store.GetSession(ctx, siblingID); err != nil || row.State != SessionInProgressState {
		t.Fatalf("recovery changed sibling: %v %v", row, err)
	}
	if row, err := store.GetSession(ctx, recoveringID); err != nil || row.State != SessionWaitingState || row.Reason != "dispatcher_restarted" {
		t.Fatalf("recovery did not requeue Session: %v %v", row, err)
	}
}

func TestSessionLeaseDoesNotRequireAnEnvironment(t *testing.T) {
	store := testStore(t, 3)
	ctx := t.Context()
	const id = "test-session-without-environment"
	if _, err := createSession(store, ctx, id, "test-deleted-environment", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.EndEnvironment(ctx, environmentUID); err != nil {
		t.Fatal(err)
	}
	owner, err := store.AcquireSessionLease(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RenewSessionLease(ctx, *owner); err != nil {
		t.Fatal(err)
	}
	if err := store.ReleaseSessionLease(context.Background(), *owner); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AcquireSessionLease(ctx, id); err != nil {
		t.Fatalf("released environment-free Session is not leasable: %v", err)
	}
}

func TestDetachedInputIsInvisibleToDelivery(t *testing.T) {
	ctx := t.Context()
	store := testStore(t, 3)
	row, err := enqueueWithSession(t, store, ctx, "detached", "gone", environmentUID, input("held", "pending"))
	if err != nil {
		t.Fatal(err)
	}
	// Model a retained queue independently of deletion settlement.
	if _, err := store.DB.ExecContext(ctx, "UPDATE session_record SET environment_deleted_at=now() WHERE session_id=$1", row.SessionID); err != nil {
		t.Fatal(err)
	}
	if work, err := store.SessionsWithPendingWork(ctx); err != nil || len(work) != 0 {
		t.Fatalf("recovery scheduled detached work: %+v %v", work, err)
	}
	if session, command, err := store.SessionHead(ctx, row.SessionID); err != nil || session != nil || command != nil {
		t.Fatalf("detached delivery head: %+v %+v %v", session, command, err)
	}
}

func TestPendingScanRecoversStrandedWorkWithoutLeaseRows(t *testing.T) {
	store := testStore(t, 3)
	ctx := t.Context()
	const openingID, commandSessionID = "test-stranded-opening", "test-stranded-command-session"
	if _, err := createSession(store, ctx, openingID, "test-stranded-environment", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	row, err := enqueueWithSession(t, store, ctx, commandSessionID, "test-stranded-environment", environmentUID, input("test-stranded-command", "test input"))
	if err != nil {
		t.Fatal(err)
	}
	// Model a crashed pre-expansion worker: its in-flight work has no Session lease row.
	if _, err := store.DB.ExecContext(ctx, `UPDATE session_record SET state_value=CASE WHEN session_id=$1 THEN $2::integer ELSE $3::integer END`, openingID, SessionInProgressState, SessionAcceptedState); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `UPDATE dispatch_record SET state_value=$1,delivery_attempted=true WHERE command_id=$2`, DeliveringState, row.CommandID); err != nil {
		t.Fatal(err)
	}
	var leaseRows int
	if err := store.DB.QueryRowContext(ctx, `SELECT count(*) FROM session_delivery_lease`).Scan(&leaseRows); err != nil || leaseRows != 0 {
		t.Fatalf("fixture leases: %d %v", leaseRows, err)
	}
	pending, err := store.SessionsWithPendingWork(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, session := range pending {
		seen[session.SessionID] = true
		owner := claimSessionOwner(t, store, session.SessionID)
		if recovered, err := store.RecoverSession(ctx, owner); err != nil || !recovered {
			t.Fatalf("recover %s: %t %v", session.SessionID, recovered, err)
		}
	}
	if len(seen) != 2 || !seen[openingID] || !seen[commandSessionID] {
		t.Fatalf("scan missed stranded work: %v", seen)
	}
	opening, head, err := store.SessionHead(ctx, openingID)
	if err != nil || opening == nil || opening.State != SessionWaitingState || head != nil {
		t.Fatalf("recovered opening head: %v %v %v", opening, head, err)
	}
	opening, head, err = store.SessionHead(ctx, commandSessionID)
	if err != nil || opening != nil || head == nil || head.State != QueueState || !head.DeliveryAttempted {
		t.Fatalf("recovered command head: %v %v %v", opening, head, err)
	}
}

func TestSessionCreationRequiresExactPlacement(t *testing.T) {
	s := testStore(t, 3)
	ctx := t.Context()
	const id = "test-placement"
	create := func() (*Session, error) {
		return createSession(s, ctx, id, "original", environmentUID, &sessionpb.SessionSpec{}, nil)
	}
	for range 2 {
		session, err := create()
		if err != nil || session.PlacementGeneration != 1 {
			t.Fatalf("create or retry: %v, %v", session, err)
		}
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE session_placement SET environment_uid=gen_random_uuid() WHERE session_id=$1", id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession(ctx, id); err == nil {
		t.Fatal("accepted placement for a same-name replacement")
	}
}

func TestPlacementChangeFencesLiveLease(t *testing.T) {
	s := testStore(t, 3)
	ctx := t.Context()
	row, err := enqueueWithSession(t, s, ctx, "placement-change", "original", environmentUID, input("pending", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	owner := claimSessionOwner(t, s, row.SessionID)
	if _, err := s.DB.ExecContext(ctx, "UPDATE session_placement SET generation=generation+1 WHERE session_id=$1", row.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewSessionLease(ctx, owner); !errors.Is(err, lease.ErrLost) {
		t.Fatalf("stale lease renewed: %v", err)
	}
	if claimed, err := s.Settle(ctx, row.CommandID, owner, []dispatcherpb.DeliveryState{QueueState}, DeliveringState, "", nil); err != nil || claimed != nil {
		t.Fatalf("stale generation claimed work: %v %v", claimed, err)
	}
	if err := s.ReleaseSessionLease(ctx, owner); err != nil {
		t.Fatal(err)
	}
	successor := claimSessionOwner(t, s, row.SessionID)
	if successor.PlacementGeneration != 2 {
		t.Fatalf("successor generation = %d", successor.PlacementGeneration)
	}
	if claimed, err := s.Settle(ctx, row.CommandID, successor, []dispatcherpb.DeliveryState{QueueState}, DeliveringState, "", nil); err != nil || claimed == nil {
		t.Fatalf("new generation lost queued work: %v %v", claimed, err)
	}
}

func TestPeerRecoversAttemptAcrossPlacementGeneration(t *testing.T) {
	ctx := t.Context()
	s, url := testStoreWithURL(t, 3)
	peer, _ := connectStore(t, ctx, url)
	row, err := enqueueWithSession(t, s, ctx, "moving", "original", environmentUID, input("attempted", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	stale := claimSessionOwner(t, s, row.SessionID)
	if claimed, err := s.Settle(ctx, row.CommandID, stale, []dispatcherpb.DeliveryState{QueueState}, DeliveringState, "", nil); err != nil || claimed == nil {
		t.Fatalf("claim: %v, %v", claimed, err)
	}
	if marked, err := s.MarkDeliveryAttempt(ctx, row.CommandID, stale); err != nil || !marked {
		t.Fatalf("attempt: %t, %v", marked, err)
	}
	// The host name and UID are unchanged. Only the generation distinguishes the attempts.
	if _, err := peer.DB.ExecContext(ctx, "UPDATE session_placement SET generation=generation+1 WHERE session_id=$1", row.SessionID); err != nil {
		t.Fatal(err)
	}
	if settled, err := s.Settle(ctx, row.CommandID, stale, []dispatcherpb.DeliveryState{DeliveringState}, FailedState, "late", nil); err != nil || settled != nil {
		t.Fatalf("late result committed: %v, %v", settled, err)
	}
	expireSessionLease(t, s, stale)
	next := claimSessionOwner(t, peer, row.SessionID)
	if recovered, err := peer.RecoverSession(ctx, next); err != nil || !recovered {
		t.Fatalf("peer recovery: %t, %v", recovered, err)
	}
	got, err := peer.GetDispatch(ctx, row.CommandID)
	if err != nil || got.State != QueueState || !got.DeliveryAttempted {
		t.Fatalf("lost uncertain delivery: %v, %v", got, err)
	}
}
