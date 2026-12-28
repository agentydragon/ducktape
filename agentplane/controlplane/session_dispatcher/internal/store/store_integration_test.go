package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestSessionAndDispatchRowMappings(t *testing.T) {
	ctx := t.Context()
	store := testStore(t, 3)
	cmd := input("command-id", "hello")
	if _, err := enqueueWithSession(t, store, ctx, "session-id", "sandbox-name", environmentUID, cmd); err != nil {
		t.Fatal(err)
	}
	// Distinct values expose swapped scan destinations even when their SQL types agree.
	if _, err := store.DB.ExecContext(ctx, `UPDATE session SET reason='session reason', traceparent='session trace' WHERE session_id=$1`, "session-id"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `UPDATE dispatch SET reason='dispatch reason', traceparent='dispatch trace' WHERE command_id=$1`, cmd.GetCommandId()); err != nil {
		t.Fatal(err)
	}
	session, err := store.GetSession(ctx, "session-id")
	if err != nil {
		t.Fatal(err)
	}
	if session.SessionID != "session-id" || session.EnvironmentName != "sandbox-name" || session.EnvironmentUID != environmentUID ||
		session.Reason != "session reason" || session.Traceparent != "session trace" || !SameIdentity(session.ExecutionIdentity, testExecutionIdentity()) {
		t.Fatalf("session readback: %+v", session)
	}
	dispatch, err := store.GetDispatch(ctx, cmd.GetCommandId())
	if err != nil {
		t.Fatal(err)
	}
	if dispatch.CommandID != cmd.GetCommandId() || dispatch.SessionID != session.SessionID ||
		dispatch.EnvironmentName != session.EnvironmentName || dispatch.EnvironmentUID != session.EnvironmentUID ||
		dispatch.Reason != "dispatch reason" || dispatch.Traceparent != "dispatch trace" || !proto.Equal(dispatch.Command, cmd) {
		t.Fatalf("dispatch readback: %+v", dispatch)
	}
}

func TestAdmissionIsDurableAndIdempotent(t *testing.T) {
	ctx := context.Background()
	store := testStore(t, 3)
	first, err := enqueueWithSession(t, store, ctx, "session-a", "sandbox-a", environmentUID, input("a", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	if first.State != QueueState || first.Attribution == nil {
		t.Fatalf("unexpected accepted row: %+v", first)
	}
	// A different store instance models a retry after a lost reply/restart.
	restarted := NewIsolatedStoreForTest(store.DB, 3)
	again, err := enqueueWithSession(t, restarted, ctx, "session-a", "sandbox-a", environmentUID, input("a", "hello"))
	if err != nil || again.Position != first.Position {
		t.Fatalf("retry: row=%+v err=%v", again, err)
	}
	if _, err := enqueueWithSession(t, restarted, ctx, "session-a", "sandbox-a", environmentUID, input("a", "other")); !errors.Is(err, ErrCommandConflict) {
		t.Fatalf("payload conflict: %v", err)
	}
	for i := 1; i < 3; i++ {
		if _, err := enqueueWithSession(t, store, ctx, "session-a", "sandbox-a", environmentUID, input(fmt.Sprintf("input-%d", i), "x")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := enqueueWithSession(t, store, ctx, "session-a", "sandbox-a", environmentUID, input("overflow", "x")); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("cap: %v", err)
	}
	rows, err := store.ListDispatchesForCaller(ctx, storeDispatchFilter("session-a"), testStoreCaller())
	if err != nil || len(rows) != 3 {
		t.Fatalf("list: %v, %v", rows, err)
	}
	for _, row := range rows {
		if row.GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER {
			t.Fatalf("accepted command was unexpectedly cancelled: %+v", row)
		}
	}
}

func TestExpiredWakeFailureStoresTypedAssessmentWithTerminalDelivery(t *testing.T) {
	ctx := context.Background()
	store := testStore(t, 3)
	uid := uuid.NewString()
	dispatch, err := enqueueWithSession(t, store, ctx, "wake-deadline-session", "sandbox-wake-deadline", uid,
		input("wake-deadline-command", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	deliveryOwner := claimSessionOwner(t, store, dispatch.SessionID)
	store.wakePolicy.Deadline = 30 * time.Second
	requestedAt := time.Now().Add(-time.Minute)
	if _, err := store.NoteWakeRequestedAt(ctx, dispatch.CommandID, deliveryOwner, false, requestedAt); err != nil {
		t.Fatal(err)
	}
	assessment := &environmentpb.WakeAssessment{
		State:      environmentpb.WakeState_WAKE_STATE_FAILED,
		Reason:     environmentpb.WakeReason_WAKE_REASON_BACKEND_STATE_UNAVAILABLE,
		ObservedAt: timestamppb.Now(), TargetGeneration: proto.Int64(5),
		Error: status.New(codes.DeadlineExceeded, "Sandbox did not become Ready before the wake deadline").Proto(),
	}
	failed, _, remaining, err := store.FailExpiredWake(ctx, dispatch.CommandID, deliveryOwner, false,
		"wake_deadline_expired", nil, assessment)
	if err != nil || remaining != 0 || failed == nil {
		t.Fatalf("expired wake: row=%+v remaining=%v error=%v", failed, remaining, err)
	}
	stored, err := store.GetDispatch(ctx, dispatch.CommandID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != FailedState || !proto.Equal(stored.WakeAssessment, assessment) {
		t.Fatalf("terminal dispatch lost typed wake failure: state=%s assessment=%v", stored.State, stored.WakeAssessment)
	}
}

func TestCreateSessionCreatesOneMailboxAndRetryKeepsIt(t *testing.T) {
	ctx := t.Context()
	store := testStore(t, 3)
	mailbox := func(sessionID string) (mailboxID string, count int) {
		t.Helper()
		if err := store.DB.QueryRowContext(ctx, "SELECT count(*), coalesce(max(mailbox_id::text), '') FROM session_mailbox WHERE session_id=$1", sessionID).Scan(&count, &mailboxID); err != nil {
			t.Fatal(err)
		}
		return mailboxID, count
	}
	spec := &sessionpb.SessionSpec{}
	if _, err := createSession(store, ctx, "session-mailbox", "sandbox-b", environmentUID, spec, nil); err != nil {
		t.Fatal(err)
	}
	first, count := mailbox("session-mailbox")
	if count != 1 {
		t.Fatalf("new Session has %d mailboxes", count)
	}
	if _, err := createSession(NewIsolatedStoreForTest(store.DB, 3), ctx, "session-mailbox", "sandbox-b", environmentUID, spec, nil); err != nil {
		t.Fatal(err)
	}
	if again, count := mailbox("session-mailbox"); count != 1 || again != first {
		t.Fatalf("retry changed mailbox: %q -> %q (%d rows)", first, again, count)
	}
	if _, err := createSession(store, ctx, "session-mailbox-other", "sandbox-b", environmentUID, spec, nil); err != nil {
		t.Fatal(err)
	}
	if other, _ := mailbox("session-mailbox-other"); other == first {
		t.Fatal("Sessions share a mailbox")
	}
}

func TestSessionOpeningRetryPreservesBinding(t *testing.T) {
	ctx := t.Context()
	store := testStore(t, 3)
	spec := &sessionpb.SessionSpec{}
	opened, err := createSession(store, ctx, "session-b", "sandbox-b", environmentUID, spec, nil)
	if err != nil || opened.State != SessionWaitingState {
		t.Fatalf("open: %+v %v", opened, err)
	}
	again, err := createSession(store, ctx, "session-b", "sandbox-b", environmentUID, spec, nil)
	if err != nil || again.CreatedAt != opened.CreatedAt {
		t.Fatalf("opening retry: %+v %v", again, err)
	}
	otherUID := "00000000-0000-4000-8000-000000000002"
	otherSpec := proto.CloneOf(spec)
	otherSpec.GetPlacement().GetEnvironmentHosted().EnvironmentUid = otherUID
	if _, err := createSession(store, ctx, "session-b", "sandbox-b", otherUID, otherSpec, nil); !errors.Is(err, ErrSessionConflict) {
		t.Fatalf("opening UID conflict: %v", err)
	}
}

func TestConcurrentSessionCapAndWakeBudget(t *testing.T) {
	ctx := context.Background()
	store := testStore(t, 2)
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := enqueueWithSession(t, store, ctx, "session-c", "sandbox-c", environmentUID, input(fmt.Sprintf("c-%d", i), "x"))
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	accepted, full := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, ErrQueueFull):
			full++
		default:
			t.Fatal(err)
		}
	}
	if accepted != 2 || full != 1 {
		t.Fatalf("cap race: accepted=%d full=%d", accepted, full)
	}
	caller := identityWakeKey("agentplane", "app", "wake-budget-app-uid")
	var wakeWG sync.WaitGroup
	wakeErrs := make(chan error, WakeLimit+1)
	wakeDurations := make(chan bool, WakeLimit+1)
	acceptedGenerations := make(chan int64, WakeLimit+1)
	for i := 0; i < WakeLimit+1; i++ {
		wakeWG.Add(1)
		go func(i int) {
			defer wakeWG.Done()
			wait, err := store.ReserveWakeAttempt(ctx, caller, environmentUID, int64(i+1))
			wakeErrs <- err
			wakeDurations <- wait > 0
			if err == nil && wait == 0 {
				acceptedGenerations <- int64(i + 1)
			}
		}(i)
	}
	wakeWG.Wait()
	close(wakeErrs)
	close(wakeDurations)
	close(acceptedGenerations)
	for err := range wakeErrs {
		if err != nil {
			t.Fatal(err)
		}
	}
	limited := 0
	for yes := range wakeDurations {
		if yes {
			limited++
		}
	}
	if limited != 1 {
		t.Fatalf("wake budget race: %d limited", limited)
	}
	var acceptedGeneration int64
	for generation := range acceptedGenerations {
		acceptedGeneration = generation
		break
	}
	if wait, err := store.ReserveWakeAttempt(ctx, caller, environmentUID, acceptedGeneration); err != nil || wait != 0 {
		t.Fatalf("same-generation retry: %v %v", wait, err)
	}
	replacement := identityWakeKey(caller.Namespace, caller.Name, "replacement-wake-budget-app-uid")
	if wait, err := store.ReserveWakeAttempt(ctx, replacement, environmentUID, acceptedGeneration); err != nil || wait != 0 {
		t.Fatalf("replacement Identity inherited old budget: %v %v", wait, err)
	}
}

func TestMixedVersionWakeWritersShareBudgetAndFenceReplacementUID(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	store, databaseURL := testStoreWithURL(t, 3)

	// Hold the old advisory key so this check proves new writers serialize with
	// previous replicas before reading or inserting their budget row.
	lockCaller := identityWakeKey("mixed-writer", "shared-lock", "shared-lock-uid")
	lockEnvironmentUID := uuid.NewString()
	lockKey := "dispatcher-wake:" + lockCaller.Namespace + ":" + lockCaller.Name
	lockTx, err := store.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal("begin old-writer lock fixture:", err)
	}
	defer lockTx.Rollback()
	if _, err := lockTx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", lockKey); err != nil {
		t.Fatal("take old-writer advisory lock:", err)
	}
	oldWriterPID := postgres.BackendPID(t, ctx, lockTx)
	newWriter, newWriterPID := connectStore(t, ctx, databaseURL)
	newWriterDone := make(chan error, 1)
	go func() {
		_, err := newWriter.ReserveWakeAttempt(ctx, lockCaller, lockEnvironmentUID, 1)
		newWriterDone <- err
	}()
	postgres.WaitForBlocker(t, ctx, store.DB, newWriterPID, oldWriterPID)
	if err := lockTx.Commit(); err != nil {
		t.Fatal("release old-writer advisory lock:", err)
	}
	if err := <-newWriterDone; err != nil {
		t.Fatal("new writer after old lock release:", err)
	}

	// An interleaved old/new burst consumes one shared ten-wake budget even
	// though old writes use the empty UID and current writes use the live UID.
	mixedCaller := identityWakeKey("mixed-writer", "shared-cap", "shared-cap-uid")
	mixedEnvironmentUID := uuid.NewString()
	type reservationResult struct {
		limited bool
		err     error
	}
	const reservations = WakeLimit + 4
	results := make(chan reservationResult, reservations)
	var wg sync.WaitGroup
	for i := 0; i < reservations; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var wait time.Duration
			var err error
			if i%2 == 0 {
				wait, err = reserveWakeAttemptAsPreviousWriter(ctx, store, mixedCaller, mixedEnvironmentUID, int64(i+1))
			} else {
				wait, err = store.ReserveWakeAttempt(ctx, mixedCaller, mixedEnvironmentUID, int64(i+1))
			}
			results <- reservationResult{limited: wait > 0, err: err}
		}(i)
	}
	wg.Wait()
	close(results)
	accepted, limited := 0, 0
	for result := range results {
		if result.err != nil {
			t.Fatal("mixed writer reservation:", result.err)
		}
		if result.limited {
			limited++
		} else {
			accepted++
		}
	}
	if accepted != WakeLimit || limited != reservations-WakeLimit {
		t.Fatalf("mixed-writer shared cap: accepted=%d limited=%d, want accepted=%d limited=%d",
			accepted, limited, WakeLimit, reservations-WakeLimit)
	}
	assertWakeAttemptCount(t, store, mixedCaller, mixedEnvironmentUID, WakeLimit)

	// Old code sees every UID for the named caller, while the new caller must
	// not inherit another nonempty UID's reservations after Identity replacement.
	replaced := identityWakeKey("mixed-writer", "uid-replacement", "old-uid")
	replacementEnvironmentUID := uuid.NewString()
	for generation := int64(1); generation <= WakeLimit; generation++ {
		if wait, err := store.ReserveWakeAttempt(ctx, replaced, replacementEnvironmentUID, generation); err != nil || wait != 0 {
			t.Fatalf("old UID reservation %d: %v %v", generation, wait, err)
		}
	}
	if wait, err := reserveWakeAttemptAsPreviousWriter(ctx, store, replaced, replacementEnvironmentUID, WakeLimit+1); err != nil || wait == 0 {
		t.Fatalf("previous writer did not count all nonempty UIDs: %v %v", wait, err)
	}
	replaced.UID = "replacement-uid"
	if wait, err := store.ReserveWakeAttempt(ctx, replaced, replacementEnvironmentUID, WakeLimit+1); err != nil || wait != 0 {
		t.Fatalf("replacement UID inherited another nonempty UID's budget: %v %v", wait, err)
	}
}

func TestOnlyRunnerAdmissionRecordsAdmission(t *testing.T) {
	ctx := context.Background()
	store := testStore(t, 3)
	const uid = "00000000-0000-4000-8000-000000000085"
	if _, err := enqueueWithSession(t, store, ctx, "admission-session", "sandbox-admission", uid, input("admission-input", "hello")); err != nil {
		t.Fatal(err)
	}
	deliveryOwner := claimSessionOwner(t, store, "admission-session")
	claimed, err := store.Settle(ctx, "admission-input", deliveryOwner, []dispatcherpb.DeliveryState{QueueState}, DeliveringState, "", nil)
	if err != nil || claimed == nil || claimed.Admission != nil {
		t.Fatalf("claimed row carries an admission: %+v %v", claimed, err)
	}
	admission := &eventlogpb.EventEntry{Cursor: 7, Origin: &eventlogpb.EventOrigin{SourceId: "runner", Sequence: 7}}
	if _, err := store.Settle(ctx, "admission-input", deliveryOwner, []dispatcherpb.DeliveryState{DeliveringState}, AdmittedState, "", admission); err != nil {
		t.Fatal(err)
	}
	if row, err := store.GetDispatch(ctx, "admission-input"); err != nil || !proto.Equal(row.Admission, admission) {
		t.Fatalf("admitted row: %+v %v", row, err)
	}
}

func TestDeletedEnvironmentWakesReplicasAndRetainsSessionCommands(t *testing.T) {
	ctx := context.Background()
	store, databaseURL := testStoreWithURL(t, 3)
	uid := "00000000-0000-4000-8000-000000000099"
	if _, err := enqueueWithSession(t, store, ctx, "session-deleted", "sandbox-deleted", uid, input("deleted-queued", "q")); err != nil {
		t.Fatal(err)
	}
	if _, err := enqueueWithSession(t, store, ctx, "session-deleted", "sandbox-deleted", uid, input("deleted-delivering", "d")); err != nil {
		t.Fatal(err)
	}
	if _, err := enqueueWithSession(t, store, ctx, "session-deleted", "sandbox-deleted", uid, input("test-deleted-cancelled", "test-cancelled-input")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE dispatch SET state_value=$2,reason='test-prior-cancellation' WHERE command_id=$1", "test-deleted-cancelled", CancelledState); err != nil {
		t.Fatal(err)
	}
	interrupt := &commandpb.Command{
		CommandId: "deleted-admitted-interrupt",
		Operation: &commandpb.Command_InterruptTurn{InterruptTurn: &commandpb.InterruptTurn{TurnId: "active-turn"}},
	}
	if _, err := enqueueWithSession(t, store, ctx, "session-deleted", "sandbox-deleted", uid, interrupt); err != nil {
		t.Fatal(err)
	}
	deliveryOwner := claimSessionOwner(t, store, "session-deleted")
	if row, err := store.Settle(ctx, interrupt.GetCommandId(), deliveryOwner, []dispatcherpb.DeliveryState{QueueState}, AdmittedState, "", &eventlogpb.EventEntry{Cursor: 17}); err != nil || row == nil {
		t.Fatalf("admit interrupt: %+v %v", row, err)
	}
	if row, err := store.Settle(ctx, "deleted-delivering", deliveryOwner, []dispatcherpb.DeliveryState{QueueState}, DeliveringState, "", nil); err != nil || row == nil {
		t.Fatalf("settle: %+v %v", row, err)
	}
	if marked, err := store.MarkDeliveryAttempt(ctx, "deleted-delivering", deliveryOwner); err != nil || !marked {
		t.Fatalf("mark in-flight delivery: %t %v", marked, err)
	}
	// Both replicas must wake to read the settled outcomes.
	subscribers := make([]<-chan struct{}, 0, 2)
	for range 2 {
		hub := testwakeups.NewHub(t, databaseURL, NotifyChannel)
		sub, unsubscribe, err := hub.Subscribe(NotifyChannel)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(unsubscribe)
		subscribers = append(subscribers, sub)
	}
	if err := store.EndEnvironment(ctx, uid); err != nil {
		t.Fatal(err)
	}
	for replica, sub := range subscribers {
		channeltest.ReceiveWithin(t, 5*time.Second, sub, fmt.Sprintf("Sandbox deletion wakeup for replica %d", replica))
	}
	if uids, err := store.ListEnvironmentUIDs(ctx); err != nil || len(uids) != 0 {
		t.Fatalf("cleanup still scans deleted Environment: %v, %v", uids, err)
	}
	if work, err := store.SessionsWithPendingWork(ctx); err != nil || len(work) != 0 {
		t.Fatalf("retained commands scheduled for delivery: %v, %v", work, err)
	}
	next, err := store.Enqueue(ctx, "session-deleted", "sandbox-deleted", uid, input("new-input", "held"), testStoreCaller())
	if err != nil || next.State != QueueState {
		t.Fatalf("detached input: %+v %v", next, err)
	}
	if err := store.EndEnvironment(ctx, uid); err != nil {
		t.Fatal(err)
	}
	if after, err := store.GetDispatch(ctx, next.CommandID); err != nil || after.State != QueueState || !after.UpdatedAt.Equal(next.UpdatedAt) {
		t.Fatalf("cleanup rewrote detached input: %+v %v", after, err)
	}
	row, err := store.GetDispatch(ctx, "deleted-queued")
	if err != nil || !proto.Equal(row.Command, input("deleted-queued", "q")) {
		t.Fatalf("retained queued input: %+v, %v", row, err)
	}
	for commandID, want := range map[string]struct {
		state  dispatcherpb.DeliveryState
		reason string
	}{
		"deleted-queued":         {QueueState, ""},
		"deleted-delivering":     {UnknownState, "sandbox_deleted"},
		"test-deleted-cancelled": {CancelledState, "test-prior-cancellation"},
		interrupt.GetCommandId(): {AdmittedState, ""},
	} {
		row, err := store.GetDispatch(ctx, commandID)
		if err != nil || row.State != want.state || row.Reason != want.reason {
			t.Fatalf("retained command %s = %+v, %v; want %s/%s", commandID, row, err, want.state, want.reason)
		}
	}
}

func TestEnvironmentCleanupWaitsForInFlightSession(t *testing.T) {
	store, databaseURL := testStoreWithURL(t, 3)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	uid, sessionID := uuid.NewString(), uuid.NewString()
	gate, err := store.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback()
	if err := sessionLock(ctx, store.q.WithTx(gate), sessionID); err != nil {
		t.Fatal(err)
	}
	gatePID := postgres.BackendPID(t, ctx, gate)
	openingStore, openingPID := connectStore(t, ctx, databaseURL)
	cleanupStore, cleanupPID := connectStore(t, ctx, databaseURL)
	opened := make(chan error, 1)
	go func() {
		_, err := createSession(openingStore, ctx, sessionID, "sandbox-race", uid, &sessionpb.SessionSpec{}, nil)
		opened <- err
	}()
	postgres.WaitForBlocker(t, ctx, store.DB, openingPID, gatePID)
	cleaned := make(chan error, 1)
	go func() {
		cleaned <- cleanupStore.EndEnvironment(ctx, uid)
	}()
	// Cleanup must wait for the transaction whose opening has not yet been inserted.
	postgres.WaitForBlocker(t, ctx, store.DB, cleanupPID, openingPID)
	if err := gate.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-opened; err != nil {
		t.Fatal(err)
	}
	if err := <-cleaned; err != nil {
		t.Fatal(err)
	}
	retained, err := store.GetSession(ctx, sessionID)
	if err != nil || retained.EnvironmentDeletedAt == nil || retained.State != SessionFailedState {
		t.Fatalf("cleanup did not settle the in-flight opening: %+v %v", retained, err)
	}
}

func TestSessionRejectionSerializesWithAdmissionAndFencesSessionLeases(t *testing.T) {
	for _, harness := range []sessionpb.Harness{sessionpb.Harness_HARNESS_CODEX, sessionpb.Harness_HARNESS_CENTRAL_SAMPLER} {
		t.Run(harness.String(), func(t *testing.T) {
			store, databaseURL := testStoreWithURL(t, 3)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			sessionID, uid, commandID := uuid.NewString(), uuid.NewString(), uuid.NewString()
			spec := &sessionpb.SessionSpec{Placement: sessionplacement.ForHarness(harness, uid)}
			if _, err := createSession(store, ctx, sessionID, "test-rejection-race", uid, spec, nil); err != nil {
				t.Fatal(err)
			}
			staleDelivery := claimSessionOwner(t, store, sessionID)
			expireSessionLease(t, store, staleDelivery)
			deliveryOwner := claimSessionOwner(t, store, sessionID)
			if row, err := store.RejectSession(ctx, sessionID, staleDelivery, []dispatcherpb.SessionStatus_Materialization{SessionWaitingState}, "stale rejection"); err != nil || row != nil {
				t.Fatalf("stale Session lease settled opening: %+v %v", row, err)
			}
			gate, err := store.DB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer gate.Rollback()
			if _, err := gate.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "command:"+commandID); err != nil {
				t.Fatal(err)
			}
			gatePID := postgres.BackendPID(t, ctx, gate)
			admitter, admitterPID := connectStore(t, ctx, databaseURL)
			rejecter, rejecterPID := connectStore(t, ctx, databaseURL)
			admitted := make(chan error, 1)
			go func() {
				_, err := enqueueWithSession(t, admitter, ctx, sessionID, "test-rejection-race", uid, input(commandID, "concurrent command"))
				admitted <- err
			}()
			postgres.WaitForBlocker(t, ctx, store.DB, admitterPID, gatePID)
			rejected := make(chan error, 1)
			go func() {
				_, err := rejecter.RejectSession(ctx, sessionID, deliveryOwner, []dispatcherpb.SessionStatus_Materialization{SessionWaitingState}, "proven rejection")
				rejected <- err
			}()
			// Admission has the Session lock but has not inserted the command yet.
			postgres.WaitForBlocker(t, ctx, store.DB, rejecterPID, admitterPID)
			if err := gate.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-admitted; err != nil {
				t.Fatal(err)
			}
			if err := <-rejected; err != nil {
				t.Fatal(err)
			}
			if row, err := store.GetDispatch(ctx, commandID); err != nil || row.State != FailedState {
				t.Fatalf("rejection missed concurrent admission: %+v %v", row, err)
			}
			if err := store.EndEnvironment(ctx, uid); err != nil {
				t.Fatal(err)
			}
			if row, err := store.RejectSession(ctx, sessionID, deliveryOwner, []dispatcherpb.SessionStatus_Materialization{SessionFailedState}, "late rejection"); err != nil || row != nil {
				t.Fatalf("rejection resurrected cleaned state: %+v %v", row, err)
			}
		})
	}
}

func TestDeliveryAttemptAndDeletionFenceOrderings(t *testing.T) {
	for _, markFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("mark-first=%t", markFirst), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			store, databaseURL := testStoreWithURL(t, 3)
			head, err := enqueueWithSession(t, store, ctx, "fence-order-session", "sandbox-worker", environmentUID, input("fence-order-input", "hello"))
			if err != nil {
				t.Fatal(err)
			}
			deliveryOwner := claimSessionOwner(t, store, head.SessionID)
			if _, err := store.Settle(ctx, head.CommandID, deliveryOwner, []dispatcherpb.DeliveryState{QueueState}, DeliveringState, "", nil); err != nil {
				t.Fatal(err)
			}
			marker, markerPID := connectStore(t, ctx, databaseURL)
			deleter, deleterPID := connectStore(t, ctx, databaseURL)
			gate, err := store.DB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer gate.Rollback()
			var gatePID int
			if err := gate.QueryRowContext(ctx, "SELECT pg_backend_pid() FROM session_delivery_lease WHERE session_id=$1 FOR UPDATE", head.SessionID).Scan(&gatePID); err != nil {
				t.Fatal(err)
			}
			marked := make(chan bool, 1)
			errors := make(chan error, 2)
			mark := func() {
				value, err := marker.MarkDeliveryAttempt(ctx, head.CommandID, deliveryOwner)
				marked <- value
				errors <- err
			}
			deleteEnvironment := func() { errors <- deleter.EndEnvironment(ctx, environmentUID) }
			// Queue the real transactions in both lock orders before opening the gate.
			if markFirst {
				go mark()
				postgres.WaitForBlocker(t, ctx, store.DB, markerPID, gatePID)
				go deleteEnvironment()
				postgres.WaitForBlocker(t, ctx, store.DB, deleterPID, markerPID)
			} else {
				go deleteEnvironment()
				postgres.WaitForBlocker(t, ctx, store.DB, deleterPID, gatePID)
				go mark()
				postgres.WaitForBlocker(t, ctx, store.DB, markerPID, deleterPID)
			}
			if err := gate.Commit(); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := <-errors; err != nil {
					t.Fatal(err)
				}
			}
			if got := <-marked; got != markFirst {
				t.Fatalf("marker permission=%t, want %t", got, markFirst)
			}
			want := QueueState
			if markFirst {
				want = UnknownState
			}
			var state dispatcherpb.DeliveryState
			if err := store.DB.QueryRowContext(ctx, "SELECT state_value FROM dispatch WHERE command_id=$1", head.CommandID).Scan(&state); err != nil {
				t.Fatal(err)
			}
			if state != want {
				t.Fatalf("ordered deletion state = %s, want %s", state, want)
			}
			if marked, err := store.MarkDeliveryAttempt(ctx, head.CommandID, deliveryOwner); err != nil || marked {
				t.Fatalf("deleted worker gained permission to forward: %t, %v", marked, err)
			}
		})
	}
}

func TestDetachedInputUsesExactSessionOwner(t *testing.T) {
	ctx := t.Context()
	store := testStore(t, 3)
	id := uuid.NewString()
	owner := IdentityCaller{Identity: testExecutionIdentity(), Proof: IdentitySVID{}}
	if _, err := createSessionForCaller(store, ctx, id, "gone", environmentUID, &sessionpb.SessionSpec{}, nil, owner.Identity, owner); err != nil {
		t.Fatal(err)
	}
	if err := store.EndEnvironment(ctx, environmentUID); err != nil {
		t.Fatal(err)
	}
	command := input("after-deletion", "hold until attached")
	send := func(c Caller) (*Dispatch, error) {
		return store.Enqueue(ctx, id, "gone", environmentUID, command, c)
	}
	if _, err := send(owner); !errors.Is(err, ErrEnvironmentDeleted) {
		t.Fatalf("legacy deletion accepted input: %v", err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE session SET retain_detached_input=true, state_value=$2 WHERE session_id=$1", id, SessionAcceptedState); err != nil {
		t.Fatal(err)
	}
	foreign := IdentityCaller{Identity: &identitypb.Identity{Name: owner.Identity.Name, Uid: uuid.NewString()}, Proof: IdentitySVID{}}
	if _, err := send(foreign); !errors.Is(err, ErrNotFound) {
		t.Fatalf("replacement Identity gained access: %v", err)
	}
	first, err := send(owner)
	if err != nil || first.State != QueueState {
		t.Fatalf("detached send: %+v %v", first, err)
	}
	if retry, err := send(owner); err != nil || retry.Position != first.Position {
		t.Fatalf("detached retry: %+v %v", retry, err)
	}
}

func TestSessionTransactionChecksRetainedAuthorityBeforeConflict(t *testing.T) {
	store := testStore(t, 3)
	owner := &identitypb.Identity{Name: "transaction-owner", Uid: "00000000-0000-4000-8000-00000000a006"}
	foreign := &identitypb.Identity{Name: "transaction-foreign", Uid: "00000000-0000-4000-8000-00000000a007"}
	ownerCaller := IdentityCaller{Identity: owner, Proof: IdentitySVID{}}
	foreignCaller := IdentityCaller{Identity: foreign, Proof: IdentitySVID{}}
	id, uid := uuid.NewString(), uuid.NewString()
	spec := &sessionpb.SessionSpec{}
	if _, err := createSessionForCaller(store, t.Context(), id, "transaction-sandbox", uid,
		spec, nil, owner, ownerCaller); err != nil {
		t.Fatal(err)
	}
	// This is the transactional path after another opener wins the Session-ID lock,
	// including when the API's initial read did not yet see that winning opening.
	for _, name := range []string{"transaction-sandbox", "conflicting-sandbox"} {
		conflictingSpec := &sessionpb.SessionSpec{}
		if _, err := createSessionForCaller(store, t.Context(), id, name, uid,
			conflictingSpec, nil, foreign, foreignCaller); !errors.Is(err, ErrNotFound) {
			t.Fatalf("transaction exposed an existing opening to foreign Identity: %v", err)
		}
	}
}

func TestDeletedAdmittedInputRetainsKnownAdmissionWithUnknownEffect(t *testing.T) {
	ctx := t.Context()
	store := testStore(t, 3)
	head, err := enqueueWithSession(t, store, ctx, "admitted-effect-session", "sandbox-worker", environmentUID, input("admitted-effect-input", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	deliveryOwner := claimSessionOwner(t, store, head.SessionID)
	admission := &eventlogpb.EventEntry{Cursor: 17}
	if _, err := store.Settle(ctx, head.CommandID, deliveryOwner, []dispatcherpb.DeliveryState{QueueState}, AdmittedState, "", admission); err != nil {
		t.Fatal(err)
	}
	if err := store.EndEnvironment(ctx, environmentUID); err != nil {
		t.Fatal(err)
	}
	row, err := store.GetDispatch(ctx, head.CommandID)
	if err != nil || row.State != UnknownState || !proto.Equal(row.Admission, admission) || !proto.Equal(row.Command, head.Command) {
		t.Fatalf("retained input = %+v, %v; want original command and admission with unknown effect", row, err)
	}
}

func TestServiceProofSurvivesLostReplies(t *testing.T) {
	ctx := t.Context()
	store := testStore(t, 3)
	creator := &identitypb.Identity{Name: "original", Uid: uuid.NewString()}
	execution := testExecutionIdentity()
	action := ActionCorrelation{RequestID: uuid.NewString(), ExecutionID: uuid.NewString()}
	caller := IdentityCaller{
		Identity: creator, AdditionalOwners: []*identitypb.Identity{execution},
		Proof: IdentityServiceDelegation{ActorSPIFFEID: peertls.ActionsURI, Action: action},
	}
	id := uuid.NewString()
	spec := &sessionpb.SessionSpec{}
	command := input(uuid.NewString(), "test")
	if _, err := createSessionForCaller(store, ctx, id, "sandbox", environmentUID, spec, nil, execution, caller); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Enqueue(ctx, id, "sandbox", environmentUID, command, caller); err != nil {
		t.Fatal(err)
	}

	// Retry from a new process with a new Action envelope. Both receipts must
	// carry the originally admitted proof, including the distinct creator UID.
	restarted := NewIsolatedStoreForTest(store.DB, 3)
	caller.Proof = IdentityServiceDelegation{ActorSPIFFEID: peertls.ActionsURI, Action: ActionCorrelation{
		RequestID: uuid.NewString(), ExecutionID: uuid.NewString(),
	}}
	session, err := createSessionForCaller(restarted, ctx, id, "sandbox", environmentUID, spec, nil, execution, caller)
	if err != nil || !SameIdentity(session.ExecutionIdentity, execution) {
		t.Fatalf("Session retry: %+v, %v", session, err)
	}
	dispatch, err := restarted.Enqueue(ctx, id, "sandbox", environmentUID, command, caller)
	if err != nil {
		t.Fatal(err)
	}
	for table, recorded := range map[string]Attribution{"session": session.Attribution, "dispatch": dispatch.Attribution} {
		a, ok := recorded.(*ServiceAttribution)
		if !ok || a.ActorSPIFFEID != peertls.ActionsURI || !SameIdentity(a.Identity, creator) || a.Action == nil || *a.Action != action {
			t.Fatalf("%s retry proof = %#v", table, recorded)
		}
		if n := postgres.Count(t, store.DB, "SELECT count(*) FROM "+table+` WHERE service_spiffe_id=$1
			AND delegated_identity_name=$2 AND delegated_identity_uid=$3::uuid
			AND action_request_id=$4::uuid AND action_execution_id=$5::uuid`,
			peertls.ActionsURI, creator.Name, creator.Uid, action.RequestID, action.ExecutionID); n != 1 {
			t.Fatalf("%s: typed reader cannot recover the original proof", table)
		}
	}
}

func TestWorkloadProofKeepsPodProvenance(t *testing.T) {
	ctx := t.Context()
	store := testStore(t, 3)
	owner := testExecutionIdentity()
	for _, pod := range []*PodIdentity{nil, {Name: "pod", UID: uuid.NewString()}} {
		caller := IdentityCaller{Identity: owner, Proof: IdentitySVID{Pod: pod}}
		id := uuid.NewString()
		session, err := createSessionForCaller(store, ctx, id, "sandbox", environmentUID, &sessionpb.SessionSpec{}, nil, owner, caller)
		if err != nil {
			t.Fatal(err)
		}
		dispatch, err := store.Enqueue(ctx, id, "sandbox", environmentUID, input(uuid.NewString(), "test"), caller)
		if err != nil {
			t.Fatal(err)
		}
		for _, recorded := range []Attribution{session.Attribution, dispatch.Attribution} {
			a, ok := recorded.(*IdentityAttribution)
			if !ok || !SameIdentity(a.Identity, owner) || (pod == nil) != (a.Pod == nil) || pod != nil && *a.Pod != *pod {
				t.Fatalf("workload proof = %#v, want Pod %+v", recorded, pod)
			}
		}
	}
}

// Old placements encoded a nested name (1) and UID (2) in field 1.
func legacyTarget(name, uid string) []byte {
	target := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), name)
	target = protowire.AppendString(protowire.AppendTag(target, 2, protowire.BytesType), uid)
	return protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), target)
}

func TestHistoricalPlacementReceipts(t *testing.T) {
	ctx := t.Context()
	queue := testStore(t, 3)
	for _, harness := range []sessionpb.Harness{sessionpb.Harness_HARNESS_CODEX, sessionpb.Harness_HARNESS_CENTRAL_SAMPLER} {
		t.Run(harness.String(), func(t *testing.T) {
			id := uuid.NewString()
			spec := &sessionpb.SessionSpec{Placement: sessionplacement.ForHarness(harness, environmentUID), Instructions: "original"}
			first, err := createSession(queue, ctx, id, "host", environmentUID, spec, nil)
			if err != nil {
				t.Fatal(err)
			}
			save := func(uid string, mixed bool) *sessionpb.SessionSpec {
				t.Helper()
				legacy := proto.CloneOf(spec)
				if !mixed {
					legacy.Placement = sessionplacement.ForHarness(harness, "")
				}
				var target proto.Message = legacy.Placement.GetEnvironmentHosted()
				if harness == sessionpb.Harness_HARNESS_CENTRAL_SAMPLER {
					target = legacy.Placement.GetCentralSamplerV1()
				}
				target.ProtoReflect().SetUnknown(legacyTarget("host", uid))
				data, err := Wire(legacy)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := queue.DB.ExecContext(ctx, "UPDATE session SET spec=$1 WHERE session_id=$2", data, id); err != nil {
					t.Fatal(err)
				}
				return legacy
			}
			legacy := save(environmentUID, false)
			row, err := queue.GetSession(ctx, id)
			if err != nil || !proto.Equal(row.Spec, spec) {
				t.Fatalf("read historical placement: %+v, %v", row, err)
			}
			for _, retry := range []*sessionpb.SessionSpec{spec, legacy} {
				if err := row.MatchRequest(first.Placement, first.ExecutionIdentity, retry, nil); err != nil {
					t.Fatalf("matching retry: %v", err)
				}
			}
			changed := proto.CloneOf(spec)
			changed.Instructions = "different"
			if err := row.MatchRequest(first.Placement, first.ExecutionIdentity, changed, nil); !errors.Is(err, ErrSessionConflict) {
				t.Fatalf("changed instructions: %v", err)
			}
			save(uuid.NewString(), false)
			if _, err := queue.GetSession(ctx, id); err == nil {
				t.Fatal("accepted historical UID inconsistent with SQL projection")
			}
			save(environmentUID, true)
			if _, err := queue.GetSession(ctx, id); err == nil {
				t.Fatal("accepted ambiguous old and new placement")
			}
		})
	}
}

func TestDetachedHandoffRetainsTerminalReceiptsAndMovesOnlyPendingWork(t *testing.T) {
	t.Run("legacy", func(t *testing.T) { testDetachedHandoff(t, true) })
	t.Run("local", func(t *testing.T) { testDetachedHandoff(t, false) })
}

func testDetachedHandoff(t *testing.T, legacy bool) {
	ctx := t.Context()
	store := testStore(t, 3)
	id := uuid.NewString()
	caller := testStoreCaller()
	old, err := enqueueWithSession(t, store, ctx, id, "host", environmentUID, input("old", "cancel"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CancelForCaller(ctx, old.CommandID, caller); err != nil {
		t.Fatal(err)
	}
	first, err := store.GetSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if legacy {
		// MoveSession saves these original bytes in creation_spec on first handoff.
		historical := proto.CloneOf(first.Spec)
		hosted := historical.Placement.GetEnvironmentHosted()
		hosted.EnvironmentUid = ""
		hosted.ProtoReflect().SetUnknown(legacyTarget("host", environmentUID))
		data, err := Wire(historical)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB.ExecContext(ctx, "UPDATE session SET spec=$1 WHERE session_id=$2", data, id); err != nil {
			t.Fatal(err)
		}
	}
	storeUID := uuid.New()
	pin, err := Wire(&harnesshostpb.NativeContinuation{HarnessStoreUid: storeUID.String(), Harness: sessionpb.Harness_HARNESS_CODEX, NativeSessionId: "conversation"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE session SET native_continuation=$2, harness_store_uid=$3 WHERE session_id=$1", id, pin, storeUID); err != nil {
		t.Fatal(err)
	}
	if err := store.EndEnvironment(ctx, environmentUID); err != nil {
		t.Fatal(err)
	}
	pending, err := store.Enqueue(ctx, id, "host", environmentUID, input("new", "queue"), caller)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handoff{SessionID: id, Generation: 1, PreviousUID: environmentUID, DestinationName: "replacement", DestinationUID: uuid.NewString(), Seal: &sessionpb.Sealed{Cursor: 17, IncarnationUid: proto.String(uuid.NewString())}}
	if !legacy {
		h.Seal = nil
	}
	if err := store.BeginHandoff(ctx, h, caller); err != nil {
		t.Fatal(err)
	}
	other := *h
	other.DestinationName, other.DestinationUID = "other", uuid.NewString()
	if err := store.BeginHandoff(ctx, &other, caller); !errors.Is(err, ErrHandoff) {
		t.Fatalf("competing placement: %v", err)
	}
	if _, err := store.CloseSession(ctx, h.SessionID, caller); !errors.Is(err, ErrHandoff) {
		t.Fatalf("close during restore: %v", err)
	}
	retried, err := store.ReadHandoff(ctx, id, 1)
	if err != nil || !proto.Equal(retried.Seal, h.Seal) {
		t.Fatalf("reserved handoff: %+v %v", retried, err)
	}
	if legacy {
		if err := store.CompleteHandoff(ctx, h, caller); !errors.Is(err, ErrHandoff) {
			t.Fatalf("premature completion: %v", err)
		}
		if err := store.RecordHistoryTransfer(ctx, h); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.CompleteHandoff(ctx, h, caller); err != nil {
		t.Fatal(err)
	}
	if err := store.EndEnvironment(ctx, environmentUID); err != nil {
		t.Fatal(err)
	}
	row, err := store.GetSession(ctx, id)
	if err != nil || row.PlacementGeneration != 2 || row.EnvironmentUID != h.DestinationUID || row.EnvironmentDeletedAt != nil {
		t.Fatalf("placement: %+v %v", row, err)
	}
	if err := row.MatchRequest(first.Placement, first.ExecutionIdentity, first.Spec, nil); err != nil {
		t.Fatal(err)
	}
	if row.Spec.GetPlacement().GetEnvironmentHosted().GetEnvironmentUid() != h.DestinationUID {
		t.Fatal("handoff did not publish the destination UID")
	}
	if err := row.MatchRequest(first.Placement, first.ExecutionIdentity, row.Spec, nil); !errors.Is(err, ErrSessionConflict) {
		t.Fatalf("current target matched original receipt: %v", err)
	}
	receipt, err := store.GetDispatchForCaller(ctx, old.CommandID, caller)
	if err != nil || receipt.EnvironmentUID != environmentUID || receipt.State != CancelledState {
		t.Fatalf("lost cancellation: %+v %v", receipt, err)
	}
	_, head, err := store.SessionHead(ctx, id)
	if err != nil || head.CommandID != pending.CommandID || head.EnvironmentUID != h.DestinationUID {
		t.Fatalf("queue: %+v %v", head, err)
	}
}

// Intentionally omit the object column. Neither admission nor wake should
// require access to the Sandbox payload.
func createSharedEnvironment(t *testing.T, s *Store, uid string) {
	t.Helper()
	postgres.Exec(t, s.DB, `CREATE SCHEMA environment_records;
 CREATE TABLE environment_records.sandbox_record(uid uuid PRIMARY KEY);
 CREATE TABLE environment_records.environment_spec(environment_uid uuid PRIMARY KEY, delete_requested_at timestamptz)`)
	postgres.Exec(t, s.DB, `INSERT INTO environment_records.sandbox_record VALUES ($1)`, uid)
}

func TestSharedAdmissionRejectsTeardownBeforeDispatcherCleanup(t *testing.T) {
	ctx := t.Context()
	s := NewStore(postgres.Open(t, integrationDatabase.Clone(t)), 3, testWakePolicy)
	createSharedEnvironment(t, s, environmentUID)
	if _, err := createSession(s, ctx, uuid.NewString(), "host", environmentUID, &sessionpb.SessionSpec{}, nil); err == nil || errors.Is(err, ErrEnvironmentDeleted) {
		t.Fatalf("missing projection must fail without reporting deletion: %v", err)
	}
	postgres.Exec(t, s.DB, `INSERT INTO environment_records.environment_spec VALUES ($1,now())`, environmentUID)
	for _, uid := range []string{environmentUID, uuid.NewString()} {
		if _, err := createSession(s, ctx, uuid.NewString(), "host", uid, &sessionpb.SessionSpec{}, nil); !errors.Is(err, ErrEnvironmentDeleted) {
			t.Fatalf("create on unavailable UID %s: %v", uid, err)
		}
		h := &Handoff{SessionID: uuid.NewString(), Generation: 1, PreviousUID: uuid.NewString(), DestinationName: "host", DestinationUID: uid, Seal: &sessionpb.Sealed{Cursor: 17, IncarnationUid: proto.String(uuid.NewString())}}
		if err := s.BeginHandoff(ctx, h, testStoreCaller()); !errors.Is(err, ErrEnvironmentDeleted) {
			t.Fatalf("begin on unavailable UID: %v", err)
		}
		if err := s.CompleteHandoff(ctx, h, testStoreCaller()); !errors.Is(err, ErrEnvironmentDeleted) {
			t.Fatalf("complete on unavailable UID: %v", err)
		}
	}
}

func TestTeardownRejectsNewWorkButAllowsSettlement(t *testing.T) {
	ctx := t.Context()
	s := NewStore(postgres.Open(t, integrationDatabase.Clone(t)), 3, testWakePolicy)
	createSharedEnvironment(t, s, environmentUID)
	postgres.Exec(t, s.DB, `INSERT INTO environment_records.environment_spec VALUES ($1,NULL)`, environmentUID)
	head, err := enqueueWithSession(t, s, ctx, "session", "host", environmentUID, input("first", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	owner := claimSessionOwner(t, s, head.SessionID)
	if _, err := s.Settle(ctx, head.CommandID, owner, []dispatcherpb.DeliveryState{QueueState}, DeliveringState, "", nil); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, s.DB, `UPDATE environment_records.environment_spec SET delete_requested_at=now() WHERE environment_uid=$1`, environmentUID)
	if _, err := s.Enqueue(ctx, head.SessionID, "host", environmentUID, input("second", "later"), testStoreCaller()); !errors.Is(err, ErrEnvironmentDeleted) {
		t.Fatalf("enqueue during teardown: %v", err)
	}
	receipt := &eventlogpb.EventEntry{Cursor: 17}
	got, err := s.Settle(ctx, head.CommandID, owner, []dispatcherpb.DeliveryState{DeliveringState}, AdmittedState, "", receipt)
	if err != nil || got == nil || got.State != AdmittedState || !proto.Equal(got.Admission, receipt) {
		t.Fatalf("settlement during teardown: %+v, %v", got, err)
	}
}
