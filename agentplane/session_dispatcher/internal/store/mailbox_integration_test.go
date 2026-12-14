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
	if _, err := createSession(store, t.Context(), sessionID, "sandbox-m", sandboxUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	return store
}

var testMailboxLimits = MailboxLimits{MessageBodyBytes: 1024, UnacknowledgedMessagesPerSender: 4}

func testMailboxMessage(key, body string) MailboxMessage {
	return MailboxMessage{
		SenderIdentityName: "sender", SenderIdentityUID: "00000000-0000-4000-8000-00000000b001",
		SenderSandbox: "sender-sandbox", IdempotencyKey: key, Body: body,
	}
}

func ownerCaller() IdentityCaller {
	return IdentityCaller{Identity: testExecutionIdentity(), Proof: IdentitySVID{}}
}

func TestMailboxAppendsShareOneGaplessCursorAndRetriesReturnTheEntry(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-mailbox")
	service := testStoreCaller()
	event := MailboxEvent{Provider: "github", SourceEventKey: "delivery-1", SubscriptionIDs: []string{"b", "a"}, Payload: []byte(`{"x":1}`)}
	first, err := store.AppendMailboxEntry(ctx, "session-mailbox", event, MailboxLimits{}, service)
	if err != nil || first.Cursor != 1 {
		t.Fatalf("event: %+v %v", first, err)
	}
	original := testMailboxMessage("k1", "hello")
	original.SenderSandboxUID = "original-uid"
	message, err := store.AppendMailboxEntry(ctx, "session-mailbox", original, testMailboxLimits, service)
	if err != nil || message.Cursor != 2 {
		t.Fatalf("message: %+v %v", message, err)
	}
	// Retries answer with the stored entry, in any subscription order, without a new cursor.
	event.SubscriptionIDs = []string{"a", "b"}
	if again, err := store.AppendMailboxEntry(ctx, "session-mailbox", event, MailboxLimits{}, service); err != nil || again.Cursor != 1 {
		t.Fatalf("event retry: %+v %v", again, err)
	}
	// Another subscription matching the same event joins the stored entry without a new cursor.
	event.SubscriptionIDs = []string{"c"}
	joined, err := store.AppendMailboxEntry(ctx, "session-mailbox", event, MailboxLimits{}, service)
	if err != nil || joined.Cursor != 1 || !slices.Equal(joined.Content.(MailboxEvent).SubscriptionIDs, []string{"a", "b", "c"}) {
		t.Fatalf("event joined by another subscription: %+v %v", joined, err)
	}
	if _, entries, err := store.MailboxEntriesAfter(ctx, "session-mailbox", 0, 1, service); err != nil ||
		!slices.Equal(entries[0].Content.(MailboxEvent).SubscriptionIDs, []string{"a", "b", "c"}) {
		t.Fatalf("stored subscriptions: %+v %v", entries, err)
	}
	event.SubscriptionIDs = []string{"b", "a"}
	// A retry from another Sandbox of the same Identity retains the first attribution.
	retry := original
	retry.SenderSandboxUID = "replacement-uid"
	if again, err := store.AppendMailboxEntry(ctx, "session-mailbox", retry, testMailboxLimits, service); err != nil ||
		again.Cursor != 2 || again.Content.(MailboxMessage).SenderSandboxUID != original.SenderSandboxUID || again.Content.(MailboxMessage).ID != message.Content.(MailboxMessage).ID {
		t.Fatalf("message retry: %+v %v", again, err)
	}
	event.Payload = []byte(`{"x":2}`)
	if _, err := store.AppendMailboxEntry(ctx, "session-mailbox", event, MailboxLimits{}, service); !errors.Is(err, ErrMailboxEntryConflict) {
		t.Fatalf("event conflict: %v", err)
	}
	if _, err := store.AppendMailboxEntry(ctx, "session-mailbox", testMailboxMessage("k1", "other"), testMailboxLimits, service); !errors.Is(err, ErrMailboxEntryConflict) {
		t.Fatalf("message conflict: %v", err)
	}
	// The same key from another sender Identity is a different message.
	other := testMailboxMessage("k1", "hello")
	other.SenderIdentityUID = "00000000-0000-4000-8000-00000000b002"
	if entry, err := store.AppendMailboxEntry(ctx, "session-mailbox", other, testMailboxLimits, service); err != nil || entry.Cursor != 3 {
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
	entry, err := store.AppendMailboxEntry(t.Context(), "session-no-subscriptions",
		MailboxEvent{Provider: "github", SourceEventKey: "k", Payload: []byte("x")}, MailboxLimits{}, testStoreCaller())
	if err != nil || len(entry.Content.(MailboxEvent).SubscriptionIDs) != 0 {
		t.Fatalf("event without subscriptions: %+v %v", entry, err)
	}
}

func TestMailboxAcknowledgementIsMonotoneAndBounded(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-ack")
	service := testStoreCaller()
	for i := range 3 {
		if _, err := store.AppendMailboxEntry(ctx, "session-ack", testMailboxMessage(fmt.Sprint(i), "x"), testMailboxLimits, service); err != nil {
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
		if _, err := store.AppendMailboxEntry(ctx, "session-quota", testMailboxMessage(fmt.Sprint(i), "x"), testMailboxLimits, service); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.AppendMailboxEntry(ctx, "session-quota", testMailboxMessage("over", "x"), testMailboxLimits, service); !errors.Is(err, ErrMailboxQuota) {
		t.Fatalf("over quota: %v", err)
	}
	// A retry of an accepted message is not new work, even at quota.
	if _, err := store.AppendMailboxEntry(ctx, "session-quota", testMailboxMessage("0", "x"), testMailboxLimits, service); err != nil {
		t.Fatalf("retry at quota: %v", err)
	}
	if _, err := store.AcknowledgeMailbox(ctx, "session-quota", 1, ownerCaller()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendMailboxEntry(ctx, "session-quota", testMailboxMessage("over", "x"), testMailboxLimits, service); err != nil {
		t.Fatalf("after ack: %v", err)
	}
}

func TestMailboxMessageBodyBounds(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-body")
	for _, body := range []string{"", string(make([]byte, testMailboxLimits.MessageBodyBytes+1)), "\xff"} {
		if _, err := store.AppendMailboxEntry(ctx, "session-body", testMailboxMessage("k", body), testMailboxLimits, testStoreCaller()); !errors.Is(err, ErrMailboxMessageBodyInvalid) {
			t.Fatalf("body of %d bytes: %v", len(body), err)
		}
	}
}

func TestMailboxMessageRequiresConfiguredLimits(t *testing.T) {
	store := mailboxFixture(t, "session-limits")
	if _, err := store.AppendMailboxEntry(t.Context(), "session-limits", testMailboxMessage("k", "x"), MailboxLimits{}, testStoreCaller()); err == nil {
		t.Fatal("append without limits was accepted")
	}
}

func TestMailboxAuthorization(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-auth")
	service := testStoreCaller()
	if _, err := store.AppendMailboxEntry(ctx, "session-auth", testMailboxMessage("k", "x"), testMailboxLimits, service); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendMailboxEntry(ctx, "session-auth", testMailboxMessage("k2", "x"), testMailboxLimits, ownerCaller()); !errors.Is(err, ErrMailboxServiceCallerOnly) {
		t.Fatalf("owner append: %v", err)
	}
	if _, err := store.AppendMailboxEntry(ctx, "session-auth", MailboxEvent{Provider: "p", SourceEventKey: "k", Payload: []byte("x")}, MailboxLimits{}, ownerCaller()); !errors.Is(err, ErrMailboxServiceCallerOnly) {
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

func TestSessionWithoutMailboxFailsPrecondition(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-legacy")
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM session_mailbox WHERE session_id = 'session-legacy'"); err != nil {
		t.Fatal(err)
	}
	service := testStoreCaller()
	if _, err := store.AppendMailboxEntry(ctx, "session-legacy", testMailboxMessage("k", "x"), testMailboxLimits, service); !errors.Is(err, ErrNoMailbox) {
		t.Fatalf("append: %v", err)
	}
	if _, _, err := store.MailboxEntriesAfter(ctx, "session-legacy", 0, 10, service); !errors.Is(err, ErrNoMailbox) {
		t.Fatalf("read: %v", err)
	}
	if _, err := store.AcknowledgeMailbox(ctx, "session-legacy", 0, service); !errors.Is(err, ErrNoMailbox) {
		t.Fatalf("ack: %v", err)
	}
	if _, err := store.AppendMailboxEntry(ctx, "no-such-session", testMailboxMessage("k", "x"), testMailboxLimits, service); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing Session: %v", err)
	}
}

// Different replicas can race to deliver one provider event and a retried direct message.
func TestMailboxConcurrentRetriesAndRestart(t *testing.T) {
	ctx := t.Context()
	const session = "session-concurrent"
	first, url := testStoreWithURL(t, 3)
	if _, err := createSession(first, ctx, session, "sandbox-m", sandboxUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	second, _ := connectStore(t, ctx, url)
	event := MailboxEvent{Provider: "github", SourceEventKey: "same", Payload: []byte("payload")}
	message := testMailboxMessage("same", "hello")
	limits := MailboxLimits{MessageBodyBytes: 1024, UnacknowledgedMessagesPerSender: 1}
	service := testStoreCaller()
	start := make(chan struct{})
	results := make(chan error, 4)
	for i, replica := range []*Store{first, second} {
		delivery := event
		delivery.SubscriptionIDs = []string{fmt.Sprint(i)}
		for _, content := range []MailboxContent{delivery, message} {
			go func() {
				<-start
				_, err := replica.AppendMailboxEntry(ctx, session, content, limits, service)
				results <- err
			}()
		}
	}
	close(start)
	for range 4 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	for _, replica := range []*Store{first, second} {
		if err := replica.DB.Close(); err != nil {
			t.Fatal(err)
		}
	}
	restarted, _ := connectStore(t, ctx, url)
	mailbox, entries, err := restarted.MailboxEntriesAfter(ctx, session, 0, 10, service)
	if err != nil || mailbox.LastCursor != 2 || len(entries) != 2 {
		t.Fatalf("after restart: mailbox=%+v entries=%v err=%v", mailbox, entries, err)
	}
	for i, entry := range entries {
		if entry.Cursor != int64(i+1) {
			t.Fatalf("entry %d has cursor %d", i, entry.Cursor)
		}
		switch value := entry.Content.(type) {
		case MailboxEvent:
			if !slices.Equal(value.SubscriptionIDs, []string{"0", "1"}) {
				t.Fatalf("subscriptions: %v", value.SubscriptionIDs)
			}
		case MailboxMessage:
			if value.Body != message.Body {
				t.Fatalf("message: %+v", value)
			}
		default:
			t.Fatalf("unexpected content: %T", value)
		}
	}
	if _, err := restarted.AppendMailboxEntry(ctx, session, testMailboxMessage("another", "hi"), limits, service); !errors.Is(err, ErrMailboxQuota) {
		t.Fatalf("quota after restart: %v", err)
	}
	event.SourceEventKey = "next"
	if next, err := restarted.AppendMailboxEntry(ctx, session, event, limits, service); err != nil || next.Cursor != 3 {
		t.Fatalf("next event: %+v %v", next, err)
	}
}
