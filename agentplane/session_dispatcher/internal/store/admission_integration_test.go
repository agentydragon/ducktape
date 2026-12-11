package store

import (
	"context"
	"errors"
	"testing"
	"time"

	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func closedSessionFixture(t *testing.T, sessionID string) *Store {
	t.Helper()
	store := testStore(t, 8)
	if _, err := createSession(store, t.Context(), sessionID, "sandbox-m", sandboxUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE session SET state_value=$2 WHERE session_id=$1", sessionID, SessionAcceptedState); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestClosingASessionHoldsItsQueuedCommandsAndReopeningResumesThemInOrder(t *testing.T) {
	ctx := t.Context()
	store := closedSessionFixture(t, "session-closed-queue")
	caller := testStoreCaller()
	for _, id := range []string{"first", "second"} {
		if _, err := store.Enqueue(ctx, "session-closed-queue", "sandbox-m", sandboxUID, input(id, id), caller); err != nil {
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
	if _, err := store.Enqueue(ctx, "session-closed-queue", "sandbox-m", sandboxUID, input("third", "third"), caller); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("new command on a closed Session: %v", err)
	}
	// A retry of a command accepted before the close is the same command, not a new one.
	if replay, err := store.Enqueue(ctx, "session-closed-queue", "sandbox-m", sandboxUID, input("first", "first"), caller); err != nil || replay.CommandID != "first" {
		t.Fatalf("replay on a closed Session: %+v, %v", replay, err)
	}

	if reopened, err := store.ReopenSession(ctx, "session-closed-queue", caller); err != nil || reopened.ClosedAt != nil {
		t.Fatalf("reopen: %+v, %v", reopened, err)
	}
	if _, head, err := store.SessionHead(ctx, "session-closed-queue"); err != nil || head == nil || head.CommandID != "first" || head.DeliveryBlocker != nil {
		t.Fatalf("head after reopen: %+v, %v", head, err)
	}
	if _, err := store.Enqueue(ctx, "session-closed-queue", "sandbox-m", sandboxUID, input("third", "third"), caller); err != nil {
		t.Fatalf("command after reopen: %v", err)
	}
}

func TestClosingAndReopeningKeepOtherBlockersAndOtherSessions(t *testing.T) {
	ctx := t.Context()
	store := closedSessionFixture(t, "session-closed-a")
	if _, err := createSession(store, ctx, "session-open-b", "sandbox-m", sandboxUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	caller := testStoreCaller()
	if _, err := store.Enqueue(ctx, "session-closed-a", "sandbox-m", sandboxUID, input("a1", "a"), caller); err != nil {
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
	if _, err := createSession(store, ctx, sessionID, "sandbox-m", sandboxUID, &sessionpb.SessionSpec{}, nil); err != nil {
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
	if _, err := gate.ExecContext(ctx, "SELECT session_id FROM session WHERE session_id=$1 FOR UPDATE", sessionID); err != nil {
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
	if _, err := createSession(store, ctx, sessionID, "sandbox-m", sandboxUID, &sessionpb.SessionSpec{}, nil); err != nil {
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
	if err := store.EndSandbox(ctx, sandboxUID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReopenSession(ctx, "session-reopen-deleted", caller); !errors.Is(err, ErrSandboxDeleted) {
		t.Fatalf("reopen after deletion: %v", err)
	}
	session, err := store.GetSession(ctx, "session-reopen-deleted")
	if err != nil || session.ClosedAt == nil || session.EnvironmentDeletedAt == nil {
		t.Fatalf("deleted Session changed: %+v, %v", session, err)
	}
}

func TestArchiveClosesAndUnarchiveKeepsAdmissionClosed(t *testing.T) {
	ctx := t.Context()
	store := closedSessionFixture(t, "session-archive")
	caller := testStoreCaller()
	if _, err := store.Enqueue(ctx, "session-archive", "sandbox-m", sandboxUID, input("queued-before-archive", "hello"), caller); err != nil {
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
	if _, err := store.DB.ExecContext(ctx, "UPDATE session SET closed_at=NULL WHERE session_id=$1", "session-archive"); err == nil {
		t.Fatal("database accepted an open archived Session")
	}
	if _, head, err := store.SessionHead(ctx, "session-archive"); err != nil || head != nil {
		t.Fatalf("archived Session offers head %+v, %v", head, err)
	}
	unarchived, err := store.UnarchiveSession(ctx, "session-archive", caller)
	if err != nil || unarchived.ArchivedAt != nil || unarchived.ClosedAt == nil {
		t.Fatalf("unarchive: %+v, %v", unarchived, err)
	}
	if _, err := store.Enqueue(ctx, "session-archive", "sandbox-m", sandboxUID, input("after-unarchive", "hello"), caller); !errors.Is(err, ErrSessionClosed) {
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
