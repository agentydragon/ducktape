package store

import (
	"bytes"
	"errors"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func pendingSubscription(t *testing.T, s *Store, session string) uuid.UUID {
	t.Helper()
	sub, err := s.CreateSubscription(t.Context(), session, SubscriptionSpec{
		Provider: "github", ProviderSPIFFEID: testStoreCaller().SPIFFEID,
		Source: []byte{18, 3, 10, 1, 'a'}, Key: uuid.NewString(), Days: 1,
	}, &dispatcherconfig.SubscriptionLimits{ActivePerSession: proto.Int32(64), SessionsPerIdentity: proto.Int32(2)}, ownerCaller())
	if err != nil {
		t.Fatal(err)
	}
	return sub.ID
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
	if _, err := s.UpdateSubscription(ctx, session, cancelled, nil, ownerCaller()); err != nil {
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
	if mailbox, err := s.GetMailbox(ctx, session, ownerCaller()); err != nil || mailbox.LastCursor != 1 {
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

func TestSubscriptionExpiryReclaimsQuotaAndRenewalRechecksIt(t *testing.T) {
	ctx := t.Context()
	const session = "renew-expired"
	s := mailboxFixture(t, session)
	id := pendingSubscription(t, s, session)
	if _, err := s.DB.ExecContext(ctx, `UPDATE mailbox_subscription SET created_at=now()-interval '2 days', expires_at=now()-interval '1 day' WHERE subscription_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	expired, err := s.GetSubscription(ctx, session, id, ownerCaller())
	if err != nil {
		t.Fatal(err)
	}
	limits := &dispatcherconfig.SubscriptionLimits{ActivePerSession: proto.Int32(1), SessionsPerIdentity: proto.Int32(1)}
	newer, err := s.CreateSubscription(ctx, session, SubscriptionSpec{Key: "other", Days: 7, Provider: "actions", ProviderSPIFFEID: testStoreCaller().SPIFFEID, Source: []byte("target")}, limits, ownerCaller())
	if err != nil {
		t.Fatal(err)
	}
	renewal := &Renewal{Version: expired.Version, Days: 1, Limits: limits}
	if _, err := s.UpdateSubscription(ctx, session, id, renewal, ownerCaller()); !errors.Is(err, ErrSubscriptionQuota) {
		t.Fatalf("renewal exceeded quota: %v", err)
	}
	if _, err := s.DecideSubscription(ctx, newer.ID, SubscriptionDecision{Detail: "no access"}, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if renewed, err := s.UpdateSubscription(ctx, session, id, renewal, ownerCaller()); err != nil || renewed.Version <= expired.Version {
		t.Fatalf("renew after rejection: %v %v", renewed, err)
	}
}

func TestConcurrentSessionsCompeteForOneSubscriptionSlot(t *testing.T) {
	ctx := t.Context()
	s := mailboxFixture(t, "first")
	if _, err := createSession(s, ctx, "second", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	limits := &dispatcherconfig.SubscriptionLimits{ActivePerSession: proto.Int32(1), SessionsPerIdentity: proto.Int32(1)}
	results := make(chan error, 2)
	start := make(chan struct{})
	for _, session := range []string{"first", "second"} {
		go func() {
			<-start
			_, err := s.CreateSubscription(ctx, session, SubscriptionSpec{
				Provider: "github", ProviderSPIFFEID: testStoreCaller().SPIFFEID,
				Source: []byte("target"), Key: "same-key", Days: 1,
			}, limits, ownerCaller())
			results <- err
		}()
	}
	close(start)
	a, b := <-results, <-results
	if !(a == nil && errors.Is(b, ErrSubscriptionQuota) || b == nil && errors.Is(a, ErrSubscriptionQuota)) {
		t.Fatalf("expected one creation and one quota refusal, got %v and %v", a, b)
	}
}

func TestArchiveSummarizesLiveSubscriptionsOnce(t *testing.T) {
	ctx := t.Context()
	const session = "archive-watches"
	s := mailboxFixture(t, session)
	active := pendingSubscription(t, s, session)
	pending := pendingSubscription(t, s, session)
	rejected := pendingSubscription(t, s, session)
	if _, err := s.DecideSubscription(ctx, active, SubscriptionDecision{Accepted: true}, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DecideSubscription(ctx, rejected, SubscriptionDecision{Detail: "denied"}, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	for _, change := range []admissionChange{archiveSession, closeSession, unarchiveSession, reopenSession, reopenSession, closeSession, reopenSession} {
		if _, err := s.setAdmission(ctx, session, testStoreCaller(), change); err != nil {
			t.Fatal(err)
		}
	}
	box, entries, err := s.MailboxEntriesAfter(ctx, session, 0, 10, ownerCaller())
	if err != nil || len(entries) != 3 || box.Acknowledged != 0 {
		t.Fatalf("mailbox %+v entries %v: %v", box, entries, err)
	}
	event := entries[2].Content.(MailboxEvent)
	if len(event.SubscriptionIDs) != 2 || !slices.Contains(event.SubscriptionIDs, active.String()) || !slices.Contains(event.SubscriptionIDs, pending.String()) || bytes.Count(event.Payload, []byte(`"repository":"a"`)) != 2 {
		t.Fatalf("summary: %+v %s", event, event.Payload)
	}
}

// A retried creation matches the source that another release stored in another encoding.
func TestSubscriptionRetryMatchesSourceStoredInAnotherEncoding(t *testing.T) {
	ctx := t.Context()
	const session = "retried-subscription"
	s := mailboxFixture(t, session)
	limits := &dispatcherconfig.SubscriptionLimits{ActivePerSession: proto.Int32(4), SessionsPerIdentity: proto.Int32(2)}
	spec := SubscriptionSpec{
		Provider: "github", ProviderSPIFFEID: testStoreCaller().SPIFFEID,
		Source: []byte{18, 3, 10, 1, 'a'}, Key: "retried-key", Days: 1,
	}
	created, err := s.CreateSubscription(ctx, session, spec, limits, ownerCaller())
	if err != nil {
		t.Fatal(err)
	}
	// The same GitHub source twice: parsing merges them into one.
	if _, err := s.DB.ExecContext(ctx, `UPDATE mailbox_subscription SET source_spec = $2 WHERE subscription_id = $1`,
		created.ID, []byte{18, 3, 10, 1, 'a', 18, 3, 10, 1, 'a'}); err != nil {
		t.Fatal(err)
	}
	if retried, err := s.CreateSubscription(ctx, session, spec, limits, ownerCaller()); err != nil || retried.ID != created.ID {
		t.Fatalf("retry of a source stored in another encoding: %+v %v", retried, err)
	}
	changed := spec
	changed.Source = []byte{18, 3, 10, 1, 'b'}
	if _, err := s.CreateSubscription(ctx, session, changed, limits, ownerCaller()); !errors.Is(err, ErrSubscriptionConflict) {
		t.Fatalf("retry with another source: %v", err)
	}
}
