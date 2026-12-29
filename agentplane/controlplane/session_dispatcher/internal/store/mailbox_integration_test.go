package store

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
)

func mailboxFixture(t *testing.T, sessionID string) *Store {
	t.Helper()
	store := testStore(t, 3)
	if _, err := createSession(store, t.Context(), sessionID, "environment-m", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	return store
}

var testMailboxLimits = MailboxLimits{MessageBodyBytes: 1024, UnacknowledgedMessagesPerSender: 4}

func testMailboxMessage(key, body string) MailboxMessage {
	return MailboxMessage{
		SenderIdentityName: "sender", SenderIdentityUID: "00000000-0000-4000-8000-00000000b001",
		SenderEnvironmentName: "sender-environment", IdempotencyKey: key, Body: body,
	}
}

func ownerCaller() IdentityCaller {
	return IdentityCaller{Identity: testExecutionIdentity(), Proof: IdentitySVID{}}
}

func TestMailboxReadsPriorDispatcherSender(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "prior-writer")
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO mailbox_entry
		(session_id, cursor, kind, message_id, sender_identity_name, sender_identity_uid,
		 sender_sandbox, sender_sandbox_uid, idempotency_key, body)
		VALUES ('prior-writer', 1, 2, gen_random_uuid(), 'sender', gen_random_uuid()::text,
		        'worker', 'original-uid', 'prior-key', 'hello')`); err != nil {
		t.Fatal(err)
	}
	row, err := store.q.GetMailboxEntry(ctx, "prior-writer", 1)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := mailboxEntryFrom(row)
	if err != nil {
		t.Fatal(err)
	}
	if message := entry.Content.(MailboxMessage); message.SenderEnvironmentName != "worker" || message.SenderEnvironmentUID != "original-uid" {
		t.Fatalf("lost sender attribution: %+v", message)
	}
}

func TestPriorDispatcherUpdatesNewEventSubscriptions(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "prior-update")
	event := MailboxEvent{Provider: "github", SourceEventKey: "delivery", SubscriptionIDs: []string{"a"}, Payload: []byte("{}")}
	if _, err := store.AppendMailboxEvent(ctx, "prior-update", event, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `UPDATE mailbox_entry SET subscription_ids = ARRAY['a','b']
		WHERE session_id = 'prior-update' AND cursor = 1`); err != nil {
		t.Fatal(err)
	}
	_, entries, err := store.MailboxEntriesAfter(ctx, "prior-update", 0, 1, testStoreCaller())
	if err != nil || len(entries) != 1 || !slices.Equal(entries[0].Content.(MailboxEvent).SubscriptionIDs, []string{"a", "b"}) {
		t.Fatalf("prior Dispatcher subscription update: %+v %v", entries, err)
	}
}

func TestMailboxAppendsShareOneGaplessCursorAndRetriesReturnTheEntry(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-mailbox")
	service := testStoreCaller()
	event := MailboxEvent{Provider: "github", SourceEventKey: "delivery-1", SubscriptionIDs: []string{"b", "a"}, Payload: []byte(`{"x":1}`)}
	first, err := store.AppendMailboxEvent(ctx, "session-mailbox", event, service)
	if err != nil || first.Cursor != 1 {
		t.Fatalf("event: %+v %v", first, err)
	}
	original := testMailboxMessage("k1", "hello")
	original.SenderEnvironmentUID = "original-uid"
	message, err := store.AppendMailboxMessage(ctx, "session-mailbox", original, testMailboxLimits, service)
	if err != nil || message.Cursor != 2 {
		t.Fatalf("message: %+v %v", message, err)
	}
	// Retries answer with the stored entry, in any subscription order, without a new cursor.
	event.SubscriptionIDs = []string{"a", "b"}
	if again, err := store.AppendMailboxEvent(ctx, "session-mailbox", event, service); err != nil || again.Cursor != 1 {
		t.Fatalf("event retry: %+v %v", again, err)
	}
	// Another subscription matching the same event joins the stored entry without a new cursor.
	event.SubscriptionIDs = []string{"c"}
	joined, err := store.AppendMailboxEvent(ctx, "session-mailbox", event, service)
	if err != nil || joined.Cursor != 1 || !slices.Equal(joined.Content.(MailboxEvent).SubscriptionIDs, []string{"a", "b", "c"}) {
		t.Fatalf("event joined by another subscription: %+v %v", joined, err)
	}
	if _, entries, err := store.MailboxEntriesAfter(ctx, "session-mailbox", 0, 1, service); err != nil ||
		!slices.Equal(entries[0].Content.(MailboxEvent).SubscriptionIDs, []string{"a", "b", "c"}) {
		t.Fatalf("stored subscriptions: %+v %v", entries, err)
	}
	event.SubscriptionIDs = []string{"b", "a"}
	// A retry from another Environment of the same Identity retains the first attribution.
	retry := original
	retry.SenderEnvironmentUID = "replacement-uid"
	if again, err := store.AppendMailboxMessage(ctx, "session-mailbox", retry, testMailboxLimits, service); err != nil ||
		again.Cursor != 2 || again.Content.(MailboxMessage).SenderEnvironmentUID != original.SenderEnvironmentUID || again.Content.(MailboxMessage).ID != message.Content.(MailboxMessage).ID {
		t.Fatalf("message retry: %+v %v", again, err)
	}
	event.Payload = []byte(`{"x":2}`)
	if _, err := store.AppendMailboxEvent(ctx, "session-mailbox", event, service); !errors.Is(err, ErrMailboxEntryConflict) {
		t.Fatalf("event conflict: %v", err)
	}
	if _, err := store.AppendMailboxMessage(ctx, "session-mailbox", testMailboxMessage("k1", "other"), testMailboxLimits, service); !errors.Is(err, ErrMailboxEntryConflict) {
		t.Fatalf("message conflict: %v", err)
	}
	// The same key from another sender Identity is a different message.
	other := testMailboxMessage("k1", "hello")
	other.SenderIdentityUID = "00000000-0000-4000-8000-00000000b002"
	if entry, err := store.AppendMailboxMessage(ctx, "session-mailbox", other, testMailboxLimits, service); err != nil || entry.Cursor != 3 {
		t.Fatalf("other sender: %+v %v", entry, err)
	}
	mailbox, entries, err := store.MailboxEntriesAfter(ctx, "session-mailbox", 1, 10, service)
	if err != nil || mailbox.LastCursor != 3 || len(entries) != 2 || entries[0].Cursor != 2 || entries[1].Cursor != 3 {
		t.Fatalf("read after 1: %+v %+v %v", mailbox, entries, err)
	}
	if _, ok := entries[0].Content.(MailboxMessage); !ok {
		t.Fatalf("entry content: %T", entries[0].Content)
	}
}

func TestMailboxEventWithoutSubscriptionsIsStored(t *testing.T) {
	store := mailboxFixture(t, "session-no-subscriptions")
	entry, err := store.AppendMailboxEvent(t.Context(), "session-no-subscriptions",
		MailboxEvent{Provider: "github", SourceEventKey: "k", Payload: []byte("x")}, testStoreCaller())
	if err != nil || len(entry.Content.(MailboxEvent).SubscriptionIDs) != 0 {
		t.Fatalf("event without subscriptions: %+v %v", entry, err)
	}
}

func TestMailboxAcknowledgementIsMonotoneAndBounded(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-ack")
	service := testStoreCaller()
	for i := range 3 {
		if _, err := store.AppendMailboxMessage(ctx, "session-ack", testMailboxMessage(fmt.Sprint(i), "x"), testMailboxLimits, service); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.AcknowledgeMailbox(ctx, "session-ack", 4, ownerCaller()); !errors.Is(err, ErrMailboxAcknowledgeTooFar) {
		t.Fatalf("beyond last: %v", err)
	}
	if mailbox, err := store.AcknowledgeMailbox(ctx, "session-ack", 2, ownerCaller()); err != nil || mailbox.Acknowledged != 2 {
		t.Fatalf("ack 2: %+v %v", mailbox, err)
	}
	if mailbox, err := store.AcknowledgeMailbox(ctx, "session-ack", 1, ownerCaller()); err != nil || mailbox.Acknowledged != 2 {
		t.Fatalf("older ack moved the cursor: %+v %v", mailbox, err)
	}
}

func TestMailboxSenderQuotaCountsOnlyUnacknowledgedMessages(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-quota")
	service := testStoreCaller()
	for i := range testMailboxLimits.UnacknowledgedMessagesPerSender {
		if _, err := store.AppendMailboxMessage(ctx, "session-quota", testMailboxMessage(fmt.Sprint(i), "x"), testMailboxLimits, service); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.AppendMailboxMessage(ctx, "session-quota", testMailboxMessage("over", "x"), testMailboxLimits, service); !errors.Is(err, ErrMailboxQuota) {
		t.Fatalf("over quota: %v", err)
	}
	renamed := testMailboxMessage("other-label", "x")
	renamed.SenderIdentityName = "different-label"
	if _, err := store.AppendMailboxMessage(ctx, "session-quota", renamed, testMailboxLimits, service); !errors.Is(err, ErrMailboxQuota) {
		t.Fatalf("a new label bypassed the UID quota: %v", err)
	}
	// A retry of an accepted message is not new work, even at quota.
	if _, err := store.AppendMailboxMessage(ctx, "session-quota", testMailboxMessage("0", "x"), testMailboxLimits, service); err != nil {
		t.Fatalf("retry at quota: %v", err)
	}
	if _, err := store.AcknowledgeMailbox(ctx, "session-quota", 1, ownerCaller()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendMailboxMessage(ctx, "session-quota", testMailboxMessage("over", "x"), testMailboxLimits, service); err != nil {
		t.Fatalf("after ack: %v", err)
	}
}

func TestMailboxMessageBodyBounds(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-body")
	for _, body := range []string{"", string(make([]byte, testMailboxLimits.MessageBodyBytes+1)), "\xff"} {
		if _, err := store.AppendMailboxMessage(ctx, "session-body", testMailboxMessage("k", body), testMailboxLimits, testStoreCaller()); !errors.Is(err, ErrMailboxMessageBodyInvalid) {
			t.Fatalf("body of %d bytes: %v", len(body), err)
		}
	}
}

func TestMailboxMessageRequiresConfiguredLimits(t *testing.T) {
	store := mailboxFixture(t, "session-limits")
	if _, err := store.AppendMailboxMessage(t.Context(), "session-limits", testMailboxMessage("k", "x"), MailboxLimits{}, testStoreCaller()); err == nil {
		t.Fatal("append without limits was accepted")
	}
}

func TestMailboxAuthorization(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-auth")
	service := testStoreCaller()
	if _, err := store.AppendMailboxMessage(ctx, "session-auth", testMailboxMessage("k", "x"), testMailboxLimits, service); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendMailboxMessage(ctx, "session-auth", testMailboxMessage("k2", "x"), testMailboxLimits, ownerCaller()); !errors.Is(err, ErrMailboxServiceCallerOnly) {
		t.Fatalf("owner append: %v", err)
	}
	if _, err := store.AppendMailboxEvent(ctx, "session-auth", MailboxEvent{Provider: "p", SourceEventKey: "k", Payload: []byte("x")}, ownerCaller()); !errors.Is(err, ErrMailboxServiceCallerOnly) {
		t.Fatalf("owner event append: %v", err)
	}
	stranger := IdentityCaller{Identity: &identitypb.Identity{Name: "dispatcher-test-identity", Uid: "00000000-0000-4000-8000-00000000a999"}, Proof: IdentitySVID{}}
	// Same name, other incarnation: the Session and its mailbox do not exist for it.
	if _, _, err := store.MailboxEntriesAfter(ctx, "session-auth", 0, 10, stranger); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger read: %v", err)
	}
	if _, err := store.AcknowledgeMailbox(ctx, "session-auth", 1, stranger); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger ack: %v", err)
	}
	if _, entries, err := store.MailboxEntriesAfter(ctx, "session-auth", 0, 10, ownerCaller()); err != nil || len(entries) != 1 {
		t.Fatalf("owner read: %v %v", entries, err)
	}
}

func TestMailboxRequiresSession(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session")
	service := testStoreCaller()
	if _, _, err := store.MailboxEntriesAfter(ctx, "no-such-session", 0, 10, service); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read: %v", err)
	}
	if _, err := store.AcknowledgeMailbox(ctx, "no-such-session", 0, service); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ack: %v", err)
	}
	if _, err := store.AppendMailboxMessage(ctx, "no-such-session", testMailboxMessage("k", "x"), testMailboxLimits, service); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing Session: %v", err)
	}
}
