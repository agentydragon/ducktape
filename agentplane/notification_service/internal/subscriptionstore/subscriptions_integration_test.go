package subscriptionstore

import (
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"

	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/google/uuid"
)

func requireEqual(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestRepeatedFollowsOfAWatchKeepOneRowAndItsProgress(t *testing.T) {
	f := newFixture(t)
	id := uuid.New()
	source := actionsSource()
	expires := time.Now().Add(time.Hour)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if err := f.Follow(t.Context(), id, f.owner(), source, sourceadapter.ActionsAuthorization{}, expires); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	watch := f.get(t, id)
	if watch.SessionID != ProviderKey(id) || watch.Cancelled || !sourceadapter.SourcesEqual(watch.Source, source) {
		t.Fatalf("watch = %+v", watch)
	}
	if got := postgres.Count(t, f.db, `SELECT count(*) FROM subscription WHERE id = $1`, id); got != 1 {
		t.Fatalf("%d rows, want 1", got)
	}

	// A later scan never resets progress the worker recorded.
	postgres.Exec(t, f.db, `UPDATE subscription SET actions_after_sequence = 9 WHERE id = $1`, id)
	if err := f.Follow(t.Context(), id, f.owner(), source, sourceadapter.ActionsAuthorization{}, time.Now().Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, f.db, `SELECT count(*) FROM subscription WHERE id = $1 AND actions_after_sequence = 9`, id); got != 1 {
		t.Fatal("a repeated Follow reset the watch's progress")
	}
}

func TestRefreshFollowExtendsOnlyTheOwnersWatch(t *testing.T) {
	f := newFixture(t)
	watch := f.follow(t, actionsSource())
	other := Owner{Identity: model.Identity{Name: "other-identity", UID: "other-identity-uid"}}
	for name, c := range map[string]struct {
		id    uuid.UUID
		owner Owner
	}{
		"another Identity": {watch.ID, other},
		"an unknown watch": {uuid.New(), f.owner()},
	} {
		if ok, err := f.RefreshFollow(t.Context(), c.id, c.owner, time.Now().Add(30*24*time.Hour)); err != nil || ok {
			t.Fatalf("%s: refreshed = %v, %v; want false", name, ok, err)
		}
	}
	requireEqual(t, f.get(t, watch.ID), watch)

	expires := time.Now().Add(30 * 24 * time.Hour).UTC().Truncate(time.Microsecond)
	if ok, err := f.RefreshFollow(t.Context(), watch.ID, f.owner(), expires); err != nil || !ok {
		t.Fatalf("refreshed = %v, %v; want true", ok, err)
	}
	if got := f.get(t, watch.ID).ExpiresAt; !got.Equal(expires) {
		t.Fatalf("expires at %s, want %s", got, expires)
	}
}

func TestRefreshingAnExpiredWatchMakesItDue(t *testing.T) {
	f := newClaimFixture(t)
	watch := f.follow(t, actionsSource())
	postgres.Exec(t, f.db, `UPDATE subscription SET next_attempt = now() + interval '1 hour', expires_at = now() - interval '1 second' WHERE id = $1`, watch.ID)
	f.requireNoSourceDue(t)
	if ok, err := f.RefreshFollow(t.Context(), watch.ID, f.owner(), time.Now().Add(time.Hour)); err != nil || !ok {
		t.Fatalf("refreshed = %v, %v; want true", ok, err)
	}
	requireEqual(t, f.sourceClaim(t).SubscriptionID, watch.ID)
}

func TestACurrentSourceFailureShowsWhenItWillBeRetried(t *testing.T) {
	f := newFixture(t)
	subscription := f.follow(t, actionsSource())
	if subscription.Failure != nil || subscription.RetryAt != nil || subscription.LastSuccessAt != nil {
		t.Fatalf("a new subscription shows %+v", subscription)
	}
	since := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	observed := since.Add(30 * time.Minute)
	retry := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	succeeded := since.Add(-time.Hour)
	postgres.Exec(t, f.db, `
		UPDATE subscription SET error = 'rate limited', error_kind = 'rate_limited', error_since = $2,
			error_observed_at = $3, next_attempt = $4, last_success_at = $5 WHERE id = $1`,
		subscription.ID, since, observed, retry, succeeded)

	failing := f.get(t, subscription.ID)
	if failing.Failure == nil || failing.Failure.Kind != model.FailureRateLimited || failing.Failure.Message != "rate limited" ||
		!failing.Failure.Since.Equal(since) || !failing.Failure.ObservedAt.Equal(observed) {
		t.Fatalf("failure = %+v", failing.Failure)
	}
	if failing.RetryAt == nil || !failing.RetryAt.Equal(retry) {
		t.Fatalf("retry at %v, want %v", failing.RetryAt, retry)
	}
	if failing.LastSuccessAt == nil || !failing.LastSuccessAt.Equal(succeeded) {
		t.Fatalf("last success at %v, want %v", failing.LastSuccessAt, succeeded)
	}

	// An expired subscription is not retried.
	f.expire(t, subscription.ID)
	if expired := f.get(t, subscription.ID); expired.Failure == nil || expired.RetryAt != nil {
		t.Fatalf("expired = %+v", expired)
	}
}
