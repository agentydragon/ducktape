package subscriptionstore

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/google/uuid"
)

func uniqueSession() string { return "session-" + uuid.NewString() }

func (f fixture) subscribeIn(t *testing.T, key, sessionID string) Subscription {
	t.Helper()
	return f.subscribe(t, sessionBody(key, sessionID))
}

func TestSessionSubscriptionsShowEachSubscriptionAndWhenItsSourceIsNextRead(t *testing.T) {
	f := newFixture(t, defaultQuotas())
	session := uniqueSession()
	failing := f.subscribeIn(t, "failing", session)
	cancelled := f.subscribeIn(t, "cancelled", session)
	f.cancel(t, cancelled.ID)
	for _, id := range []uuid.UUID{failing.ID, cancelled.ID} {
		postgres.Exec(t, f.db, `
			UPDATE subscription SET error = 'Actions Service unavailable', error_kind = 'unavailable',
				error_since = now() - interval '2 minutes', error_observed_at = now(), next_attempt = now() + interval '1 minute'
			WHERE id = $1`, id)
	}

	subscriptions, _, err := f.SessionSubscriptions(t.Context(), session, nil)
	if err != nil {
		t.Fatal(err)
	}

	byID := map[uuid.UUID]Subscription{}
	for _, status := range subscriptions {
		byID[status.ID] = status
	}
	requireEqual(t, len(byID), 2)
	for _, id := range []uuid.UUID{failing.ID, cancelled.ID} {
		status := byID[id]
		if status.Failure == nil || status.Failure.Kind != model.FailureUnavailable || status.Failure.Message != "Actions Service unavailable" {
			t.Errorf("subscription %s failure = %+v", id, status.Failure)
		}
		requireBetween(t, "NextSourceCheckAt", status.NextSourceCheckAt, time.Now().Add(55*time.Second), time.Now().Add(time.Minute))
	}
	requireEqual(t, byID[failing.ID].Cancelled, false)
	requireEqual(t, byID[failing.ID].RetryAt, byID[failing.ID].NextSourceCheckAt)
	// A cancelled subscription is not retried, though the row still says when its source would have been read.
	requireEqual(t, byID[cancelled.ID].Cancelled, true)
	requireEqual(t, byID[cancelled.ID].RetryAt, (*time.Time)(nil))
	requireEqual(t, subscriptions[0].ID.String() < subscriptions[1].ID.String(), true)
}

func TestSessionSubscriptionsRestrictExecutionIdentity(t *testing.T) {
	f := newFixture(t, defaultQuotas())
	sub := f.subscribe(t, f.body("status-owner"))
	read := func(session string, owner *Owner) []Subscription {
		t.Helper()
		got, _, err := f.SessionSubscriptions(t.Context(), session, owner)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(f.sessionID, nil); len(got) != 1 || got[0].ID != sub.ID {
		t.Fatalf("operator got %+v", got)
	}
	owner := Owner{Identity: f.identity}
	if got := read(f.sessionID, &owner); len(got) != 1 || got[0].ID != sub.ID {
		t.Fatalf("owner got %+v", got)
	}
	other := owner
	other.Identity = model.Identity{Name: "other-identity", UID: "other-identity-uid"}
	if got := read(f.sessionID, &other); len(got) != 0 {
		t.Fatalf("other account got %+v", got)
	}
	if got := read(uniqueSession(), &owner); len(got) != 0 {
		t.Fatalf("missing Session got %+v", got)
	}
}
