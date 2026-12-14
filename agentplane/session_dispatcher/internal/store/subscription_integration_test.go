package store

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func pendingSubscription(t *testing.T, s *Store, session string) uuid.UUID {
	t.Helper()
	id, err := s.CreateSubscription(t.Context(), session, SubscriptionSpec{
		Provider: "github", ProviderSPIFFEID: testStoreCaller().SPIFFEID,
		Source: []byte{10, 1, 'a'}, ExpiresAt: time.Now().Add(time.Hour),
	}, ownerCaller())
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSubscriptionDecision(t *testing.T) {
	ctx := t.Context()
	const session = "session-decision"
	s := mailboxFixture(t, session)
	id := pendingSubscription(t, s, session)
	accept := SubscriptionDecision{Accepted: true}
	if _, err := s.DecideSubscription(ctx, id, accept, ServiceCaller{SPIFFEID: "other"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong provider: %v", err)
	}
	if _, err := s.DecideSubscription(ctx, id, SubscriptionDecision{Detail: " "}, testStoreCaller()); err == nil {
		t.Fatal("rejection without an explanation succeeded")
	}
	results := make(chan error, 2)
	for range 2 {
		go func() {
			entry, err := s.DecideSubscription(ctx, id, accept, testStoreCaller())
			if err == nil && entry.Cursor != 1 {
				err = errors.New("retry allocated a second cursor")
			}
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	second := pendingSubscription(t, s, session)
	reject := SubscriptionDecision{Detail: "repository inaccessible"}
	if _, err := s.DecideSubscription(ctx, second, reject, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if entry, err := s.DecideSubscription(ctx, second, accept, testStoreCaller()); err != nil || entry.Cursor != 2 {
		t.Fatalf("retry after rejection: %+v %v", entry, err)
	}
	_, entries, err := s.MailboxEntriesAfter(ctx, session, 0, 10, ownerCaller())
	if err != nil || len(entries) != 2 {
		t.Fatalf("decision entries: %v %v", entries, err)
	}
	ids := []uuid.UUID{id, second}
	for i, want := range []string{`{"accepted":true}`, `{"accepted":false,"detail":"repository inaccessible"}`} {
		event := entries[i].Content.(MailboxEvent)
		if string(event.Payload) != want || !slices.Equal(event.SubscriptionIDs, []string{ids[i].String()}) {
			t.Errorf("entry %d: %+v", i, event)
		}
	}
}

func TestLateSubscriptionDecision(t *testing.T) {
	ctx := t.Context()
	const session = "session-late"
	s := mailboxFixture(t, session)
	cancelled := pendingSubscription(t, s, session)
	expired := pendingSubscription(t, s, session)
	closed := pendingSubscription(t, s, session)
	if err := s.CancelSubscription(ctx, session, cancelled, ownerCaller()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE mailbox_subscription SET created_at = now() - interval '2 hours',
		expires_at = now() - interval '1 hour' WHERE subscription_id = $1`, expired); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{cancelled, expired} {
		if _, err := s.DecideSubscription(ctx, id, SubscriptionDecision{Accepted: true}, testStoreCaller()); !errors.Is(err, ErrSubscriptionInactive) {
			t.Fatalf("inactive subscription %s: %v", id, err)
		}
	}
	if _, err := s.CloseSession(ctx, session, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReopenSession(ctx, session, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{cancelled, expired, closed} {
		if _, err := s.DecideSubscription(ctx, id, SubscriptionDecision{Accepted: true}, testStoreCaller()); !errors.Is(err, ErrSubscriptionInactive) {
			t.Fatalf("late decision %s: %v", id, err)
		}
	}
	if mailbox, err := s.GetMailbox(ctx, session, ownerCaller()); err != nil || mailbox.LastCursor != 0 {
		t.Fatalf("late decision advanced mailbox: %+v %v", mailbox, err)
	}
}

func TestSubscriptionDecisionRollback(t *testing.T) {
	ctx := t.Context()
	const session = "session-rollback"
	s := mailboxFixture(t, session)
	id := pendingSubscription(t, s, session)
	// Fail the final update after the entry and its cursor have been written.
	if _, err := s.DB.ExecContext(ctx, "ALTER TABLE mailbox_subscription ADD CONSTRAINT stay_pending CHECK (accepted IS NULL)"); err != nil {
		t.Fatal(err)
	}
	accept := SubscriptionDecision{Accepted: true}
	if _, err := s.DecideSubscription(ctx, id, accept, testStoreCaller()); err == nil {
		t.Fatal("decision unexpectedly committed")
	}
	mailbox, entries, err := s.MailboxEntriesAfter(ctx, session, 0, 10, ownerCaller())
	if err != nil || mailbox.LastCursor != 0 || len(entries) != 0 {
		t.Fatalf("partial commit: %+v %v %v", mailbox, entries, err)
	}
	if _, err := s.DB.ExecContext(ctx, "ALTER TABLE mailbox_subscription DROP CONSTRAINT stay_pending"); err != nil {
		t.Fatal(err)
	}
	if entry, err := s.DecideSubscription(ctx, id, accept, testStoreCaller()); err != nil || entry.Cursor != 1 {
		t.Fatalf("retry: %+v %v", entry, err)
	}
}
