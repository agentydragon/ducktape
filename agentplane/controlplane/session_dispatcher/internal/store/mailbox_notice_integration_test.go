package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
)

var testNoticeDebounce = NoticeDebounce{Quiet: 10 * time.Second, MaxWait: time.Minute, BatchableMaxWait: time.Minute}

func appendTestMessage(t *testing.T, store *Store, sessionID, key string) {
	t.Helper()
	if _, err := store.AppendMailboxMessage(t.Context(), sessionID, testMailboxMessage(key, "x"), testMailboxLimits, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
}

// prepareAfter prepares notices as if the debounce window had run out.
func prepareAfter(t *testing.T, store *Store) {
	t.Helper()
	if _, err := store.PrepareDueMailboxNotices(t.Context(), time.Now().Add(time.Hour), testNoticeDebounce, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
}

func latestNotice(t *testing.T, store *Store, sessionID string) *MailboxNotice {
	t.Helper()
	notice, err := store.LatestMailboxNotice(t.Context(), sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return notice
}

func setNoticeState(t *testing.T, ctx context.Context, store *Store, commandID string, state int32) {
	t.Helper()
	if _, err := store.DB.ExecContext(ctx, "UPDATE dispatch_record SET state_value = $2 WHERE command_id = $1", commandID, state); err != nil {
		t.Fatal(err)
	}
}

func TestMailboxNoticeWaitsForTheDebounceWindow(t *testing.T) {
	store := mailboxFixture(t, "session-debounce")
	appendTestMessage(t, store, "session-debounce", "k1")
	next, err := store.PrepareDueMailboxNotices(t.Context(), time.Now(), testNoticeDebounce, testStoreCaller())
	if err != nil {
		t.Fatal(err)
	}
	if latestNotice(t, store, "session-debounce") != nil {
		t.Fatal("notice prepared inside the quiet window")
	}
	if wait := time.Until(next); wait < 5*time.Second || wait > 11*time.Second {
		t.Fatalf("next deadline in %v, want about the quiet window", wait)
	}
	prepareAfter(t, store)
	notice := latestNotice(t, store, "session-debounce")
	if notice == nil || notice.ThroughCursor != 1 || notice.State != int32(QueueState) {
		t.Fatalf("notice after the window: %+v", notice)
	}
}

func TestMailboxNoticeIsOneSubmitInputNamingTheUnacknowledgedRange(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-text")
	for _, key := range []string{"a", "b", "c"} {
		appendTestMessage(t, store, "session-text", key)
	}
	if _, err := store.AcknowledgeMailbox(ctx, "session-text", 1, ownerCaller()); err != nil {
		t.Fatal(err)
	}
	prepareAfter(t, store)
	notice := latestNotice(t, store, "session-text")
	dispatch, err := store.GetDispatch(ctx, notice.CommandID)
	if err != nil {
		t.Fatal(err)
	}
	mailbox, err := store.GetMailbox(ctx, "session-text", testStoreCaller())
	if err != nil {
		t.Fatal(err)
	}
	text := dispatch.Command.GetSubmitInput().GetText()
	want := fmt.Sprintf(`"inbox_id":"%s","acknowledged_at_preparation":1,"through_at_preparation":3`, mailbox.ID)
	if !strings.HasPrefix(text, "Agentplane inbox notice: ") || !strings.Contains(text, want) {
		t.Fatalf("notice text %q lacks %s", text, want)
	}
	// Nothing new to announce: another pass prepares nothing.
	prepareAfter(t, store)
	if again := latestNotice(t, store, "session-text"); again.CommandID != notice.CommandID {
		t.Fatalf("second notice for the same entries: %+v", again)
	}
}

func TestMailboxNoticeWaitsForThePreviousNoticeToEnd(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-serial")
	appendTestMessage(t, store, "session-serial", "a")
	prepareAfter(t, store)
	first := latestNotice(t, store, "session-serial")
	appendTestMessage(t, store, "session-serial", "b")
	prepareAfter(t, store)
	if held := latestNotice(t, store, "session-serial"); held.CommandID != first.CommandID {
		t.Fatalf("a second notice was prepared while the first was queued: %+v", held)
	}
	setNoticeState(t, ctx, store, first.CommandID, int32(AdmittedState))
	prepareAfter(t, store)
	second := latestNotice(t, store, "session-serial")
	if second.CommandID == first.CommandID || second.ThroughCursor != 2 {
		t.Fatalf("notice after the first was admitted: %+v", second)
	}
	appendTestMessage(t, store, "session-serial", "c")
	setNoticeState(t, ctx, store, second.CommandID, int32(FailedState))
	prepareAfter(t, store)
	if third := latestNotice(t, store, "session-serial"); third.CommandID == second.CommandID || third.ThroughCursor != 3 {
		t.Fatalf("notice after the second failed: %+v", third)
	}
}

func TestMailboxNoticeSkipsEntriesTheSessionAcknowledged(t *testing.T) {
	store := mailboxFixture(t, "session-acknowledged")
	appendTestMessage(t, store, "session-acknowledged", "a")
	if _, err := store.AcknowledgeMailbox(t.Context(), "session-acknowledged", 1, ownerCaller()); err != nil {
		t.Fatal(err)
	}
	prepareAfter(t, store)
	if notice := latestNotice(t, store, "session-acknowledged"); notice != nil {
		t.Fatalf("notice for acknowledged entries: %+v", notice)
	}
}

func TestMailboxNoticeSkipsSessionsWhoseEnvironmentWasDeleted(t *testing.T) {
	store := mailboxFixture(t, "session-environment-deleted")
	appendTestMessage(t, store, "session-environment-deleted", "before")
	if err := store.EndEnvironment(t.Context(), environmentUID); err != nil {
		t.Fatal(err)
	}
	appendTestMessage(t, store, "session-environment-deleted", "after")
	next, err := store.PrepareDueMailboxNotices(t.Context(), time.Now().Add(time.Hour), testNoticeDebounce, testStoreCaller())
	if err != nil || !next.IsZero() {
		t.Fatalf("prepare after the environment was deleted: next %v, err %v", next, err)
	}
	if notice := latestNotice(t, store, "session-environment-deleted"); notice != nil {
		t.Fatalf("notice for a deleted environment: %+v", notice)
	}
}

func TestMailboxStatusReportsCountersAndWhyNoNoticeYet(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-status")
	status := func(now time.Time) *MailboxStatus {
		t.Helper()
		current, err := store.GetMailboxStatus(ctx, "session-status", now, testNoticeDebounce, ownerCaller())
		if err != nil {
			t.Fatal(err)
		}
		return current
	}
	if empty := status(time.Now()); empty.Wait != NoticeWaitNone || empty.LatestNotice != nil || empty.NoticeDueAt != nil || empty.Unannounced != 0 {
		t.Fatalf("empty mailbox: %+v", empty)
	}
	appendTestMessage(t, store, "session-status", "a")
	appendTestMessage(t, store, "session-status", "b")
	inside := status(time.Now())
	if inside.Wait != NoticeWaitDebounce || inside.Unannounced != 2 || inside.Unacknowledged != 2 || inside.NoticeDueAt == nil {
		t.Fatalf("inside the window: %+v", inside)
	}
	if due := status(time.Now().Add(time.Hour)); due.Wait != NoticeWaitDue {
		t.Fatalf("after the window: %+v", due)
	}
	prepareAfter(t, store)
	appendTestMessage(t, store, "session-status", "c")
	flight := status(time.Now().Add(time.Hour))
	if flight.Wait != NoticeWaitNoticeInFlight || flight.LatestNotice == nil || flight.LatestNotice.ThroughCursor != 2 ||
		flight.Mailbox.Covered != 2 || flight.Unannounced != 1 || flight.Unacknowledged != 3 {
		t.Fatalf("notice in flight: %+v", flight)
	}
	if _, err := store.AcknowledgeMailbox(ctx, "session-status", 3, ownerCaller()); err != nil {
		t.Fatal(err)
	}
	if done := status(time.Now()); done.Wait != NoticeWaitNone || done.Unannounced != 0 || done.Unacknowledged != 0 {
		t.Fatalf("all acknowledged: %+v", done)
	}
}

func TestSentMailboxMessageShowsOnlyTheSenderHowFarItWent(t *testing.T) {
	ctx := t.Context()
	store := mailboxFixture(t, "session-sent")
	entry, err := store.AppendMailboxMessage(ctx, "session-sent", testMailboxMessage("k", "x"), testMailboxLimits, testStoreCaller())
	if err != nil {
		t.Fatal(err)
	}
	id := entry.Content.(MailboxMessage).ID
	sender := IdentityCaller{Identity: &identitypb.Identity{Uid: "00000000-0000-4000-8000-00000000b001"}, Proof: IdentitySVID{}}
	read := func(caller Caller) (*SentMailboxMessage, error) { return store.GetSentMailboxMessage(ctx, id, caller) }
	sent, err := read(sender)
	if err != nil || sent.SessionID != "session-sent" || sent.IdempotencyKey != "k" || sent.Covered || sent.Acknowledged {
		t.Fatalf("fresh message: %+v %v", sent, err)
	}
	prepareAfter(t, store)
	if sent, err := read(sender); err != nil || !sent.Covered || sent.Acknowledged {
		t.Fatalf("after a notice: %+v %v", sent, err)
	}
	if _, err := store.AcknowledgeMailbox(ctx, "session-sent", 1, ownerCaller()); err != nil {
		t.Fatal(err)
	}
	if sent, err := read(sender); err != nil || !sent.Acknowledged {
		t.Fatalf("after the acknowledgement: %+v %v", sent, err)
	}
	if _, err := read(IdentityCaller{Identity: &identitypb.Identity{Name: "sender", Uid: "00000000-0000-4000-8000-00000000b002"}, Proof: IdentitySVID{}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another incarnation of the sender: %v", err)
	}
	if _, err := read(ownerCaller()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the recipient: %v", err)
	}
	if _, err := read(testStoreCaller()); err != nil {
		t.Fatalf("a Dispatcher service: %v", err)
	}
	if _, err := store.GetSentMailboxMessage(ctx, uuid.New(), sender); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown message: %v", err)
	}
}
