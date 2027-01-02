package store

import (
	"context"
	"errors"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

func closedSessionFixture(t *testing.T, sessionID string) *Store {
	t.Helper()
	store := testStore(t, 8)
	if _, err := createSession(store, t.Context(), sessionID, environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE session_record SET state_value=$2 WHERE session_id=$1", sessionID, SessionAcceptedState); err != nil {
		t.Fatal(err)
	}
	return store
}

// A Session with no Environment has no Environment in its placement row either, and every admission change must
// still return the placement generation.
func TestAdmissionChangesOnASessionWithoutAnEnvironment(t *testing.T) {
	ctx := t.Context()
	store := testStore(t, 8)
	const id = "session-without-environment"
	spec := &sessionpb.SessionSpec{Placement: &sessionpb.SessionPlacement{
		Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{}},
	}}
	if _, err := createSession(store, ctx, id, "", spec, nil); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name             string
		change           func(context.Context, string, Caller) (*Session, error)
		closed, archived bool
	}{
		{"close", store.CloseSession, true, false},
		{"reopen", store.ReopenSession, false, false},
		{"archive", store.ArchiveSession, true, true},
		{"unarchive", store.UnarchiveSession, true, false},
	} {
		session, err := step.change(ctx, id, testStoreCaller())
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if (session.ClosedAt != nil) != step.closed || (session.ArchivedAt != nil) != step.archived || session.PlacementGeneration != 1 {
			t.Fatalf("%s: closed_at=%v archived_at=%v placement_generation=%d", step.name, session.ClosedAt, session.ArchivedAt, session.PlacementGeneration)
		}
	}
}

func TestClosingASessionHoldsItsQueuedCommandsAndReopeningResumesThemInOrder(t *testing.T) {
	ctx := t.Context()
	store := closedSessionFixture(t, "session-closed-queue")
	caller := testStoreCaller()
	for _, id := range []string{"first", "second"} {
		if _, err := store.Enqueue(ctx, "session-closed-queue", environmentUID, input(id, id), caller); err != nil {
			t.Fatal(err)
		}
	}
	session, err := store.CloseSession(ctx, "session-closed-queue", caller)
	if err != nil || session.ClosedAt == nil {
		t.Fatalf("close: %+v, %v", session, err)
	}
	// Closing again changes nothing: the version is the one the first close wrote.
	if again, err := store.CloseSession(ctx, "session-closed-queue", caller); err != nil || again.Version != session.Version {
		t.Fatalf("second close: %+v, %v", again, err)
	}
	if _, head, err := store.SessionHead(ctx, "session-closed-queue"); err != nil || head != nil {
		t.Fatalf("closed Session offers head %+v, %v", head, err)
	}
	for _, id := range []string{"first", "second"} {
		held, err := store.GetDispatch(ctx, id)
		if err != nil || held.State != QueueState || held.DeliveryBlocker.GetKind() != environmentpb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_SESSION_CLOSED {
			t.Fatalf("held %s: %+v, %v", id, held, err)
		}
	}
	if _, err := store.Enqueue(ctx, "session-closed-queue", environmentUID, input("third", "third"), caller); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("new command on a closed Session: %v", err)
	}
	// A retry of a command accepted before the close is the same command, not a new one.
	if replay, err := store.Enqueue(ctx, "session-closed-queue", environmentUID, input("first", "first"), caller); err != nil || replay.CommandID != "first" {
		t.Fatalf("replay on a closed Session: %+v, %v", replay, err)
	}

	if reopened, err := store.ReopenSession(ctx, "session-closed-queue", caller); err != nil || reopened.ClosedAt != nil {
		t.Fatalf("reopen: %+v, %v", reopened, err)
	}
	if _, head, err := store.SessionHead(ctx, "session-closed-queue"); err != nil || head == nil || head.CommandID != "first" || head.DeliveryBlocker != nil {
		t.Fatalf("head after reopen: %+v, %v", head, err)
	}
	if _, err := store.Enqueue(ctx, "session-closed-queue", environmentUID, input("third", "third"), caller); err != nil {
		t.Fatalf("command after reopen: %v", err)
	}
}

func TestCloseAndCommandForwardingAuthorizationAreOrderedAcrossReplicas(t *testing.T) {
	for _, order := range []struct {
		name      string
		markFirst bool
	}{{"close before forwarding authorization", false}, {"forwarding authorization before close", true}} {
		t.Run(order.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			store, databaseURL := testStoreWithURL(t, 3)
			head, err := enqueueWithSession(t, store, ctx, "close-race-session", environmentUID, input("close-race-input", "hello"))
			if err != nil {
				t.Fatal(err)
			}
			owner := claimSessionOwner(t, store, head.SessionID)
			if row, err := store.Settle(ctx, head.CommandID, owner, []dispatcherpb.DeliveryState{QueueState}, DeliveringState, "", nil); err != nil || row == nil {
				t.Fatalf("claim command: %+v, %v", row, err)
			}
			closer, closerPID := connectStore(t, ctx, databaseURL)
			marker, markerPID := connectStore(t, ctx, databaseURL)
			gate, err := store.DB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer gate.Rollback()
			gatePID := postgres.BackendPID(t, ctx, gate)
			if err := sessionLock(ctx, store.q.WithTx(gate), head.SessionID); err != nil {
				t.Fatal(err)
			}

			type markResult struct {
				ok  bool
				err error
			}
			closed := make(chan error, 1)
			marked := make(chan markResult, 1)
			closeAdmission := func() {
				_, err := closer.CloseSession(ctx, head.SessionID, testStoreCaller())
				closed <- err
			}
			markAttempt := func() {
				ok, err := marker.MarkDeliveryAttempt(ctx, head.CommandID, owner)
				marked <- markResult{ok, err}
			}
			if order.markFirst {
				go markAttempt()
				postgres.WaitForBlocker(t, ctx, store.DB, markerPID, gatePID)
				go closeAdmission()
				postgres.WaitForBlocker(t, ctx, store.DB, closerPID, markerPID)
			} else {
				go closeAdmission()
				postgres.WaitForBlocker(t, ctx, store.DB, closerPID, gatePID)
				go markAttempt()
				postgres.WaitForBlocker(t, ctx, store.DB, markerPID, closerPID)
			}
			if err := gate.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-closed; err != nil {
				t.Fatal(err)
			}
			if result := <-marked; result.err != nil || result.ok != order.markFirst {
				t.Fatalf("authorized forwarding=%t, err=%v, want %t", result.ok, result.err, order.markFirst)
			}
			if order.markFirst {
				if row, err := marker.Settle(ctx, head.CommandID, owner, []dispatcherpb.DeliveryState{DeliveringState}, QueueState, "uncertain response", nil); err != nil || row == nil {
					t.Fatalf("requeue uncertain delivery: %+v, %v", row, err)
				}
			}
			if marked, err := marker.MarkDeliveryAttempt(ctx, head.CommandID, owner); err != nil || marked {
				t.Fatalf("authorized forwarding after close=%t, err=%v", marked, err)
			}
			held, err := store.GetDispatch(ctx, head.CommandID)
			if err != nil || held.State != QueueState || held.DeliveryAttempted != order.markFirst ||
				held.DeliveryBlocker.GetKind() != environmentpb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_SESSION_CLOSED {
				t.Fatalf("held command: %+v, %v", held, err)
			}
			if claimed, err := marker.Settle(ctx, head.CommandID, owner, []dispatcherpb.DeliveryState{QueueState}, DeliveringState, "", nil); err != nil || claimed != nil {
				t.Fatalf("claim from a stale open Session snapshot: %+v, %v", claimed, err)
			}
			if _, err := closer.ReopenSession(ctx, head.SessionID, testStoreCaller()); err != nil {
				t.Fatal(err)
			}
			if _, row, err := store.SessionHead(ctx, head.SessionID); err != nil || row == nil ||
				row.CommandID != head.CommandID || row.DeliveryAttempted != order.markFirst || row.DeliveryBlocker != nil {
				t.Fatalf("reopened head: %+v, %v", row, err)
			}
		})
	}
}

func TestClosingAndReopeningKeepOtherBlockersAndOtherSessions(t *testing.T) {
	ctx := t.Context()
	store := closedSessionFixture(t, "session-closed-a")
	if _, err := createSession(store, ctx, "session-open-b", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	caller := testStoreCaller()
	if _, err := store.Enqueue(ctx, "session-closed-a", environmentUID, input("a1", "a"), caller); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CloseSession(ctx, "missing-session", caller); !errors.Is(err, ErrNotFound) {
		t.Fatalf("close of a missing Session: %v", err)
	}
	if _, err := store.CloseSession(ctx, "session-closed-a", caller); err != nil {
		t.Fatal(err)
	}
	other, err := store.GetSession(ctx, "session-open-b")
	if err != nil || other.ClosedAt != nil {
		t.Fatalf("another Session closed: %+v, %v", other, err)
	}
}

func TestCloseHoldsACommandWhileAnEarlierWakeSettles(t *testing.T) {
	ctx := t.Context()
	store := testStore(t, 3)
	head, err := enqueueWithSession(t, store, ctx, "close-wake-session", environmentUID, input("close-wake-input", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	owner := claimSessionOwner(t, store, head.SessionID)
	assessment := &environmentpb.WakeAssessment{State: environmentpb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN}
	if waking, err := store.NoteWaking(ctx, head.CommandID, owner, nil, false, assessment); err != nil || !waking {
		t.Fatalf("authorize wake: %t, %v", waking, err)
	}
	if _, err := store.CloseSession(ctx, head.SessionID, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if waking, err := store.NoteWaking(ctx, head.CommandID, owner, nil, false, assessment); err != nil || waking {
		t.Fatalf("authorize another wake while closed: %t, %v", waking, err)
	}

	assessment.State = environmentpb.WakeState_WAKE_STATE_REQUESTED
	storedAt, err := store.NoteWakeRequestedAt(ctx, head.CommandID, owner, false, time.Now().Add(-2*WakeDeadline))
	if err != nil || storedAt == nil {
		t.Fatalf("record the authorized wake's result: %v, %v", storedAt, err)
	}
	blocker := &environmentpb.DeliveryBlocker{Kind: environmentpb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_ENVIRONMENT_SUSPENDED}
	if err := store.SetDeliveryAssessment(ctx, head.CommandID, owner, false, blocker, assessment); err != nil {
		t.Fatal(err)
	}
	if dispatch, _, _, err := store.FailExpiredWake(ctx, head.CommandID, owner, false, "expired wake", blocker, assessment); err != nil || dispatch != nil {
		t.Fatalf("expired wake changed a held command: %+v, %v", dispatch, err)
	}
	held, err := store.GetDispatch(ctx, head.CommandID)
	if err != nil || held.State != QueueState || held.WakeAssessment.GetState() != environmentpb.WakeState_WAKE_STATE_REQUESTED ||
		held.DeliveryBlocker.GetKind() != environmentpb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_SESSION_CLOSED {
		t.Fatalf("held command with updated wake result: %+v, %v", held, err)
	}
}

func TestClosedMailboxStaysReadableButRefusesAppendsAndAcknowledgements(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-closed-mailbox")
	service := testStoreCaller()
	event := MailboxEvent{Provider: "github", SourceEventKey: "delivery-1", Payload: []byte(`{}`)}
	if _, err := store.AppendMailboxEvent(ctx, "session-closed-mailbox", event, service); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CloseSession(ctx, "session-closed-mailbox", service); err != nil {
		t.Fatal(err)
	}
	if mailbox, entries, err := store.MailboxEntriesAfter(ctx, "session-closed-mailbox", 0, 10, service); err != nil || len(entries) != 1 || !mailbox.Closed {
		t.Fatalf("read while closed: %+v %+v, %v", mailbox, entries, err)
	}
	event.SourceEventKey = "delivery-2"
	if _, err := store.AppendMailboxEvent(ctx, "session-closed-mailbox", event, service); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("event while closed: %v", err)
	}
	if _, err := store.AppendMailboxMessage(ctx, "session-closed-mailbox", testMailboxMessage("k", "hi"), testMailboxLimits, service); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("message while closed: %v", err)
	}
	if _, err := store.AcknowledgeMailbox(ctx, "session-closed-mailbox", 1, service); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("acknowledgement while closed: %v", err)
	}

	if _, err := store.ReopenSession(ctx, "session-closed-mailbox", service); err != nil {
		t.Fatal(err)
	}
	if entry, err := store.AppendMailboxEvent(ctx, "session-closed-mailbox", event, service); err != nil || entry.Cursor != 2 {
		t.Fatalf("event after reopen: %+v, %v", entry, err)
	}
	if mailbox, err := store.AcknowledgeMailbox(ctx, "session-closed-mailbox", 2, service); err != nil || mailbox.Acknowledged != 2 {
		t.Fatalf("acknowledgement after reopen: %+v, %v", mailbox, err)
	}
}

func TestMailboxAppendAndAcknowledgementWaitForSessionClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const sessionID = "session-close-before-mailbox-writes"
	store, databaseURL := testStoreWithURL(t, 3)
	if _, err := createSession(store, ctx, sessionID, environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	appendTestMessage(t, store, sessionID, "retained")
	closer, closerPID := connectStore(t, ctx, databaseURL)
	appender, appenderPID := connectStore(t, ctx, databaseURL)
	acknowledger, acknowledgerPID := connectStore(t, ctx, databaseURL)
	caller := testStoreCaller()

	// Pause close after it acquires the Session advisory lock and before it changes admission.
	gate, err := store.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback()
	gatePID := postgres.BackendPID(t, ctx, gate)
	if _, err := gate.ExecContext(ctx, "SELECT session_id FROM session_record WHERE session_id=$1 FOR UPDATE", sessionID); err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() {
		_, err := closer.CloseSession(ctx, sessionID, caller)
		closed <- err
	}()
	postgres.WaitForBlocker(t, ctx, store.DB, closerPID, gatePID)

	appended := make(chan error, 1)
	go func() {
		_, err := appender.AppendMailboxEvent(ctx, sessionID, MailboxEvent{Provider: "github", SourceEventKey: "late"}, caller)
		appended <- err
	}()
	acknowledged := make(chan error, 1)
	go func() {
		_, err := acknowledger.AcknowledgeMailbox(ctx, sessionID, 1, caller)
		acknowledged <- err
	}()
	postgres.WaitForBlocker(t, ctx, store.DB, appenderPID, closerPID)
	postgres.WaitForBlocker(t, ctx, store.DB, acknowledgerPID, closerPID)
	if err := gate.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if err := <-appended; !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("concurrent append: %v", err)
	}
	if err := <-acknowledged; !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("concurrent acknowledgement: %v", err)
	}
	mailbox, err := store.GetMailbox(ctx, sessionID, caller)
	if err != nil || mailbox.LastCursor != 1 || mailbox.Acknowledged != 0 || !mailbox.Closed {
		t.Fatalf("mailbox after close: %+v, %v", mailbox, err)
	}
}

func TestSessionCloseWaitsForMailboxAppend(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const sessionID = "session-mailbox-write-before-close"
	store, databaseURL := testStoreWithURL(t, 3)
	if _, err := createSession(store, ctx, sessionID, environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	appender, appenderPID := connectStore(t, ctx, databaseURL)
	closer, closerPID := connectStore(t, ctx, databaseURL)
	caller := testStoreCaller()

	gate, err := store.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback()
	gatePID := postgres.BackendPID(t, ctx, gate)
	if _, err := gate.ExecContext(ctx, "SELECT session_id FROM session_mailbox WHERE session_id=$1 FOR UPDATE", sessionID); err != nil {
		t.Fatal(err)
	}
	appended := make(chan error, 1)
	go func() {
		_, err := appender.AppendMailboxEvent(ctx, sessionID, MailboxEvent{Provider: "github", SourceEventKey: "retained"}, caller)
		appended <- err
	}()
	postgres.WaitForBlocker(t, ctx, store.DB, appenderPID, gatePID)
	closed := make(chan error, 1)
	go func() {
		_, err := closer.CloseSession(ctx, sessionID, caller)
		closed <- err
	}()
	postgres.WaitForBlocker(t, ctx, store.DB, closerPID, appenderPID)
	if err := gate.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-appended; err != nil {
		t.Fatal(err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	mailbox, entries, err := store.MailboxEntriesAfter(ctx, sessionID, 0, 10, caller)
	if err != nil || !mailbox.Closed || len(entries) != 1 || entries[0].Content.(MailboxEvent).SourceEventKey != "retained" {
		t.Fatalf("read after close: %+v %+v, %v", mailbox, entries, err)
	}
}

func TestNoticesWaitWhileTheSessionIsClosedAndResumeOnReopen(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-closed-notice")
	appendTestMessage(t, store, "session-closed-notice", "k1")
	if _, err := store.CloseSession(ctx, "session-closed-notice", testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	prepareAfter(t, store)
	if notice := latestNotice(t, store, "session-closed-notice"); notice != nil {
		t.Fatalf("closed Session was sent notice %+v", notice)
	}
	if _, err := store.ReopenSession(ctx, "session-closed-notice", testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	prepareAfter(t, store)
	if notice := latestNotice(t, store, "session-closed-notice"); notice == nil || notice.ThroughCursor != 1 {
		t.Fatalf("notice after reopen: %+v", notice)
	}
}

func TestReopenRefusesDeletedRequiredEnvironment(t *testing.T) {
	ctx := t.Context()
	store := closedSessionFixture(t, "session-reopen-deleted")
	caller := testStoreCaller()
	if _, err := store.CloseSession(ctx, "session-reopen-deleted", caller); err != nil {
		t.Fatal(err)
	}
	if err := store.EndEnvironment(ctx, environmentUID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReopenSession(ctx, "session-reopen-deleted", caller); !errors.Is(err, ErrEnvironmentDeleted) {
		t.Fatalf("reopen after deletion: %v", err)
	}
	session, err := store.GetSession(ctx, "session-reopen-deleted")
	if err != nil || session.ClosedAt == nil || session.EnvironmentDeletedAt == nil {
		t.Fatalf("deleted Session changed: %+v, %v", session, err)
	}
}

// HarnessStore deletion admits closed Sessions, so a closed Session must not reopen onto a store being deleted or gone.
func TestReopenRefusesUnavailableHarnessStore(t *testing.T) {
	ctx := t.Context()
	const id = "session-reopen-store"
	store := closedSessionFixture(t, id)
	caller := testStoreCaller()
	storeUID := uuid.New()
	pin, err := Wire(&harnesshostpb.NativeContinuation{HarnessStoreUid: storeUID.String(), Harness: sessionpb.Harness_HARNESS_CODEX, NativeSessionId: "conversation"})
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB, "UPDATE session_record SET native_continuation=$2, harness_store_uid=$3 WHERE session_id=$1", id, pin, storeUID)
	postgres.Exec(t, store.DB, `CREATE SCHEMA environment_records;
 CREATE TABLE environment_records.environment_volume(uid uuid PRIMARY KEY, purpose text NOT NULL, deleting bool NOT NULL, retired bool NOT NULL)`)
	postgres.Exec(t, store.DB, `INSERT INTO environment_records.environment_volume VALUES ($1, 'HarnessStore', false, false)`, storeUID)
	if _, err := store.CloseSession(ctx, id, caller); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReopenSession(ctx, id, caller); err != nil {
		t.Fatalf("reopen onto a live store: %v", err)
	}
	if _, err := store.CloseSession(ctx, id, caller); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB, `UPDATE environment_records.environment_volume SET deleting=true WHERE uid=$1`, storeUID)
	if _, err := store.ReopenSession(ctx, id, caller); !errors.Is(err, ErrHarnessStoreUnavailable) {
		t.Fatalf("reopen onto a deleting store: %v", err)
	}
	postgres.Exec(t, store.DB, `DELETE FROM environment_records.environment_volume WHERE uid=$1`, storeUID)
	if _, err := store.ReopenSession(ctx, id, caller); !errors.Is(err, ErrHarnessStoreUnavailable) {
		t.Fatalf("reopen onto a missing store: %v", err)
	}
	if session, err := store.GetSession(ctx, id); err != nil || session.ClosedAt == nil {
		t.Fatalf("refused reopen changed the Session: %+v, %v", session, err)
	}
}

func TestArchiveClosesAndUnarchiveKeepsAdmissionClosed(t *testing.T) {
	ctx := t.Context()
	store := closedSessionFixture(t, "session-archive")
	caller := testStoreCaller()
	if _, err := store.Enqueue(ctx, "session-archive", environmentUID, input("queued-before-archive", "hello"), caller); err != nil {
		t.Fatal(err)
	}
	archived, err := store.ArchiveSession(ctx, "session-archive", caller)
	if err != nil || archived.ArchivedAt == nil || archived.ClosedAt == nil {
		t.Fatalf("archive: %+v, %v", archived, err)
	}
	if again, err := store.ArchiveSession(ctx, "session-archive", caller); err != nil || again.Version != archived.Version {
		t.Fatalf("archive retry: %+v, %v", again, err)
	}
	if _, err := store.ReopenSession(ctx, "session-archive", caller); !errors.Is(err, ErrSessionArchived) {
		t.Fatalf("reopen archived Session: %v", err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE session_record SET closed_at=NULL WHERE session_id=$1", "session-archive"); err == nil {
		t.Fatal("database accepted an open archived Session")
	}
	if _, head, err := store.SessionHead(ctx, "session-archive"); err != nil || head != nil {
		t.Fatalf("archived Session offers head %+v, %v", head, err)
	}
	unarchived, err := store.UnarchiveSession(ctx, "session-archive", caller)
	if err != nil || unarchived.ArchivedAt != nil || unarchived.ClosedAt == nil {
		t.Fatalf("unarchive: %+v, %v", unarchived, err)
	}
	if _, err := store.Enqueue(ctx, "session-archive", environmentUID, input("after-unarchive", "hello"), caller); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("unarchived Session accepted work: %v", err)
	}
	if _, err := store.ReopenSession(ctx, "session-archive", caller); err != nil {
		t.Fatal(err)
	}
	if _, head, err := store.SessionHead(ctx, "session-archive"); err != nil || head == nil || head.CommandID != "queued-before-archive" {
		t.Fatalf("head after reopening: %+v, %v", head, err)
	}
}

func TestArchiveRacingReopenLeavesSessionClosed(t *testing.T) {
	ctx := t.Context()
	store := closedSessionFixture(t, "session-archive-race")
	caller := testStoreCaller()
	if _, err := store.CloseSession(ctx, "session-archive-race", caller); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		<-start
		_, err := store.ArchiveSession(ctx, "session-archive-race", caller)
		results <- err
	}()
	go func() {
		<-start
		_, err := store.ReopenSession(ctx, "session-archive-race", caller)
		results <- err
	}()
	close(start)
	for range 2 {
		if err := <-results; err != nil && !errors.Is(err, ErrSessionArchived) {
			t.Fatal(err)
		}
	}
	session, err := store.GetSession(ctx, "session-archive-race")
	if err != nil || session.ArchivedAt == nil || session.ClosedAt == nil {
		t.Fatalf("race left Session %+v, %v", session, err)
	}
}

func TestAdmissionRetriesPreserveTheCloseTimeAndWatchVersion(t *testing.T) {
	const id = "session-admission-retries"
	ctx, caller := t.Context(), testStoreCaller()
	store := closedSessionFixture(t, id)
	closed, err := store.CloseSession(ctx, id, caller)
	if err != nil || closed.ClosedAt == nil {
		t.Fatalf("close: %+v, %v", closed, err)
	}
	archived, err := store.ArchiveSession(ctx, id, caller)
	if err != nil || archived.ClosedAt == nil || !archived.ClosedAt.Equal(*closed.ClosedAt) {
		t.Fatalf("archiving changed the original close time: %+v, %v", archived, err)
	}
	unarchived, err := store.UnarchiveSession(ctx, id, caller)
	if err != nil || unarchived.ClosedAt == nil || !unarchived.ClosedAt.Equal(*closed.ClosedAt) {
		t.Fatalf("unarchiving changed the original close time: %+v, %v", unarchived, err)
	}
	if again, err := store.UnarchiveSession(ctx, id, caller); err != nil || again.Version != unarchived.Version {
		t.Fatalf("unarchive retry: %+v, %v", again, err)
	}
	open, err := store.ReopenSession(ctx, id, caller)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := store.ReopenSession(ctx, id, caller); err != nil || again.Version != open.Version {
		t.Fatalf("reopen retry: %+v, %v", again, err)
	}
}

func TestReopenChecksDeletionEvenForOpenAndArchivedSessions(t *testing.T) {
	for _, archived := range []bool{false, true} {
		const id = "session-reopen-tombstone"
		ctx, caller := t.Context(), testStoreCaller()
		store := closedSessionFixture(t, id)
		if archived {
			if _, err := store.ArchiveSession(ctx, id, caller); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.EndEnvironment(ctx, environmentUID); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ReopenSession(ctx, id, caller); !errors.Is(err, ErrEnvironmentDeleted) {
			t.Fatalf("reopen after deletion (archived=%v): %v", archived, err)
		}
	}
}
