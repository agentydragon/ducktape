package store

import (
	"errors"
	"testing"

	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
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
