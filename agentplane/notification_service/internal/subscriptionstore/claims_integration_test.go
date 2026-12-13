package subscriptionstore

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"

	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/google/uuid"
)

// timeTolerance covers PostgreSQL's microsecond timestamps and the clocks of the test and the database, which
// are one host's.
const timeTolerance = 2 * time.Millisecond

func ptr[T any](v T) *T { return &v }

// newClaimFixture is a fixture over a database without the other tests' subscriptions: Claim takes whichever
// subscription is due, not the owner's.
func newClaimFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t, defaultQuotas())
	postgres.Exec(t, f.db, `TRUNCATE subscription CASCADE`)
	return f
}

func (f fixture) sourceClaim(t *testing.T) Claim {
	t.Helper()
	claim, err := f.ClaimSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if claim == nil {
		t.Fatal("no source work was due")
	}
	return *claim
}

func (f fixture) requireNoSourceDue(t *testing.T) {
	t.Helper()
	claim, err := f.ClaimSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if claim != nil {
		t.Fatalf("source work for subscription %s was due", claim.SubscriptionID)
	}
}

func (f fixture) nextSourceWorkAt(t *testing.T) *time.Time {
	t.Helper()
	next, err := f.NextSourceWorkAt(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func (f fixture) source(t *testing.T, claim Claim) *DueSubscription {
	t.Helper()
	due, err := f.Source(t.Context(), claim)
	if err != nil {
		t.Fatal(err)
	}
	return due
}

// makeDue makes the subscription claimable now, as the passing of its deadline does.
func (f fixture) makeDue(t *testing.T, subscriptionID uuid.UUID) {
	t.Helper()
	postgres.Exec(t, f.db, `UPDATE subscription SET next_attempt = now() - interval '1 second', claim_until = now() - interval '1 second' WHERE id = $1`, subscriptionID)
}

func requireBetween(t *testing.T, name string, got *time.Time, earliest, latest time.Time) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s is nil, want between %s and %s", name, earliest.Format(time.RFC3339Nano), latest.Format(time.RFC3339Nano))
	}
	if got.Before(earliest.Add(-timeTolerance)) || got.After(latest.Add(timeTolerance)) {
		t.Fatalf("%s = %s, want between %s and %s", name, got.Format(time.RFC3339Nano),
			earliest.Format(time.RFC3339Nano), latest.Format(time.RFC3339Nano))
	}
}

func TestConcurrentSourceClaimsNeverShareASubscription(t *testing.T) {
	testConcurrentClaims(t, (*Store).ClaimSource)
}

func testConcurrentClaims(t *testing.T, claimDue func(*Store, context.Context) (*Claim, error)) {
	t.Helper()
	f := newClaimFixture(t)
	const subscriptions, workers = 6, 12
	want := map[uuid.UUID]bool{}
	for i := range subscriptions {
		want[f.subscribe(t, sessionBody("first", fmt.Sprintf("session-%d", i))).ID] = true
	}

	var (
		mutex   sync.Mutex
		claimed []uuid.UUID
		group   sync.WaitGroup
	)
	failures := make(chan error, workers)
	for range workers {
		group.Go(func() {
			claim, err := claimDue(f.Store, context.Background())
			if err != nil {
				failures <- err
				return
			}
			if claim != nil {
				mutex.Lock()
				claimed = append(claimed, claim.SubscriptionID)
				mutex.Unlock()
			}
		})
	}
	group.Wait()
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}

	got := map[uuid.UUID]bool{}
	for _, id := range claimed {
		if got[id] {
			t.Errorf("subscription %s was claimed twice", id)
		}
		got[id] = true
	}
	requireEqual(t, got, want)
}

func TestAnExpiredLeaseIsClaimedAgainAndTheOldClaimLosesItsWrites(t *testing.T) {
	f := newClaimFixture(t)
	f.subscribe(t, f.body("first"))
	old := f.sourceClaim(t)
	postgres.Exec(t, f.db, `UPDATE subscription SET claim_until = now() - interval '1 second' WHERE id = $1`, old.SubscriptionID)

	replacement := f.sourceClaim(t)
	requireEqual(t, replacement.SubscriptionID, old.SubscriptionID)
	if err := f.ReleaseSource(t.Context(), old); !errors.Is(err, ErrClaimLost) {
		t.Errorf("a write of the old claim = %v, want ErrClaimLost", err)
	}
	if err := f.ReleaseSource(t.Context(), replacement); err != nil {
		t.Errorf("a write of the new claim = %v", err)
	}
}

func TestEveryWriteOfAClaimIsFencedByTheLease(t *testing.T) {
	losses := map[string]func(t *testing.T, f fixture, claim Claim){
		"lease expired": func(t *testing.T, f fixture, claim Claim) {
			postgres.Exec(t, f.db, `UPDATE subscription SET claim_until = now() - interval '1 second' WHERE id = $1`, claim.SubscriptionID)
		},
		"claimed by another worker": func(t *testing.T, f fixture, claim Claim) {
			postgres.Exec(t, f.db, `UPDATE subscription SET claim_until = now() - interval '1 second' WHERE id = $1`, claim.SubscriptionID)
			f.sourceClaim(t)
		},
	}
	for name, lose := range losses {
		t.Run(name, func(t *testing.T) {
			f := newClaimFixture(t)
			subscription := f.subscribe(t, f.body("first"))
			claim := f.sourceClaim(t)
			lose(t, f, claim)

			writes := map[string]func() error{
				"ReleaseSource": func() error { return f.ReleaseSource(t.Context(), claim) },
				"SourceFailed": func() error {
					return f.SourceFailed(t.Context(), claim, subscription, model.FailureUnavailable, "unavailable", time.Minute)
				},
				"SourceDeferred": func() error { return f.SourceDeferred(t.Context(), claim, subscription, time.Now().Add(time.Hour)) },
			}
			for write, run := range writes {
				if err := run(); !errors.Is(err, ErrClaimLost) {
					t.Errorf("%s = %v, want ErrClaimLost", write, err)
				}
			}
		})
	}
}

func TestClaimTakesTheDueSubscriptionThatHasWaitedLongest(t *testing.T) {
	f := newClaimFixture(t)
	newer := f.subscribe(t, f.body("newer"))
	creation := f.body("older")
	creation.Source = sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: uuid.New(), AfterSequence: 7})
	older := f.subscribe(t, creation)
	later := f.subscribe(t, f.body("later"))
	cancelled := f.subscribe(t, f.body("cancelled"))
	expired := f.subscribe(t, f.body("expired"))
	f.cancel(t, cancelled.ID)
	postgres.Exec(t, f.db, `UPDATE subscription SET expires_at = now() - interval '1 second' WHERE id = $1`, expired.ID)
	for id, wait := range map[uuid.UUID]string{
		newer.ID: "10 seconds", older.ID: "20 seconds", cancelled.ID: "30 seconds", expired.ID: "40 seconds",
	} {
		postgres.Exec(t, f.db, `UPDATE subscription SET next_attempt = now() - $2::interval WHERE id = $1`, id, wait)
	}
	postgres.Exec(t, f.db, `UPDATE subscription SET next_attempt = now() + interval '1 hour' WHERE id = $1`, later.ID)
	claim := f.sourceClaim(t)
	requireEqual(t, claim.SubscriptionID, older.ID)

	due := f.source(t, claim)
	if due == nil {
		t.Fatal("the claimed subscription was not due")
	}
	requireEqual(t, due.ID, older.ID)
	requireEqual(t, due.SourceState, sourceadapter.ActionsDueState{AfterSequence: ptr(int64(7))})

	// Postponing it is not a failure, and it is not due again until then.
	if err := f.SourceDeferred(t.Context(), claim, due.Subscription, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	requireEqual(t, f.get(t, older.ID).Failure, (*model.SourceFailure)(nil))
	if due := f.source(t, claim); due != nil {
		t.Errorf("subscription %s was due after it was postponed", due.ID)
	}

	// Its lease is still live, so the next claim is the next-oldest subscription.
	next := f.sourceClaim(t)
	requireEqual(t, next.SubscriptionID, newer.ID)
	due = f.source(t, next)
	if due == nil {
		t.Fatal("the second subscription was not due")
	}
	requireEqual(t, due.SourceState, sourceadapter.ActionsDueState{AfterSequence: ptr(int64(0))})
	if err := f.SourceDeferred(t.Context(), next, due.Subscription, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.requireNoSourceDue(t)
}

func TestSourceFailureIsShownOnTheSubscriptionAndRetried(t *testing.T) {
	f := newClaimFixture(t)
	subscription := f.subscribe(t, f.body("first"))
	claim := f.sourceClaim(t)

	fail := func(kind model.SourceFailureKind, message string) Subscription {
		t.Helper()
		due := f.source(t, claim)
		if due == nil {
			t.Fatal("the subscription was not due")
		}
		if err := f.SourceFailed(t.Context(), claim, due.Subscription, kind, message, 90*time.Second); err != nil {
			t.Fatal(err)
		}
		return f.get(t, subscription.ID)
	}
	retry := func() {
		t.Helper()
		postgres.Exec(t, f.db, `UPDATE subscription SET next_attempt = now() - interval '1 second' WHERE id = $1`, subscription.ID)
	}

	before := time.Now()
	first := fail(model.FailureUnavailable, "unavailable")
	after := time.Now()
	if first.Failure == nil || first.Failure.Kind != model.FailureUnavailable || first.Failure.Message != "unavailable" {
		t.Fatalf("failure = %+v", first.Failure)
	}
	requireBetween(t, "Since", &first.Failure.Since, before, after)
	requireBetween(t, "ObservedAt", &first.Failure.ObservedAt, before, after)
	requireBetween(t, "RetryAt", first.RetryAt, before.Add(90*time.Second), after.Add(90*time.Second))
	if first.Version != subscription.Version {
		t.Errorf("a failure changed the version from %d to %d", subscription.Version, first.Version)
	}
	// The source is not due before the retry.
	if due := f.source(t, claim); due != nil {
		t.Fatalf("subscription %s was due before its retry", due.ID)
	}

	// The same kind of failure keeps its start; a different kind starts again.
	retry()
	again := fail(model.FailureUnavailable, "still unavailable")
	if again.Failure.Message != "still unavailable" || !again.Failure.Since.Equal(first.Failure.Since) ||
		!again.Failure.ObservedAt.After(first.Failure.ObservedAt) {
		t.Errorf("same kind: %+v after %+v", again.Failure, first.Failure)
	}
	retry()
	changed := fail(model.FailureRateLimited, "rate limited")
	if changed.Failure.Kind != model.FailureRateLimited || !changed.Failure.Since.After(first.Failure.Since) {
		t.Errorf("new kind: %+v after %+v", changed.Failure, first.Failure)
	}
}

func TestSourceFailureHealthIsPerSubscription(t *testing.T) {
	f := newClaimFixture(t)
	failing := f.subscribe(t, f.body("failing"))
	healthy := f.subscribe(t, f.body("healthy"))
	postgres.Exec(t, f.db, `UPDATE subscription SET next_attempt = now() - interval '1 minute' WHERE id = $1`, failing.ID)
	claim := f.sourceClaim(t)

	due := f.source(t, claim)
	if due == nil || due.ID != failing.ID {
		t.Fatalf("source = %+v, want the failing subscription", due)
	}
	if err := f.SourceFailed(t.Context(), claim, due.Subscription, model.FailureProcessingError, "failed", time.Minute); err != nil {
		t.Fatal(err)
	}
	requireEqual(t, f.get(t, healthy.ID).Failure, (*model.SourceFailure)(nil))
	if f.get(t, failing.ID).Failure == nil {
		t.Error("the failing subscription shows no failure")
	}
}

func TestAnOutcomeReportedAfterTheSubscriptionChangedIsIgnored(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(t *testing.T, f fixture, subscription Subscription)
	}{
		{"cancelled", func(t *testing.T, f fixture, subscription Subscription) { f.cancel(t, subscription.ID) }},
		{"renewed", func(t *testing.T, f fixture, subscription Subscription) {
			f.renew(t, subscription.ID, subscription.Version, 7)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newClaimFixture(t)
			created := f.subscribe(t, f.body("first"))
			claim := f.sourceClaim(t)
			due := f.source(t, claim)
			if due == nil {
				t.Fatal("the subscription was not due")
			}
			c.change(t, f, created)
			changed := f.get(t, created.ID)
			postponed := time.Now().Add(time.Hour).Truncate(time.Microsecond)

			if err := f.SourceFailed(t.Context(), claim, due.Subscription, model.FailureUnavailable, "unavailable", time.Minute); err != nil {
				t.Fatal(err)
			}
			if err := f.SourceDeferred(t.Context(), claim, due.Subscription, postponed); err != nil {
				t.Fatal(err)
			}
			requireEqual(t, f.get(t, created.ID), changed)
			if got := postgres.Count(t, f.db, `SELECT count(*) FROM subscription WHERE id = $1 AND next_attempt = $2`, created.ID, postponed); got != 0 {
				t.Error("a postponement of the changed subscription took effect")
			}
		})
	}
}

func TestAFailureReportedAfterTheSubscriptionExpiredIsIgnored(t *testing.T) {
	f := newClaimFixture(t)
	created := f.subscribe(t, f.body("first"))
	claim := f.sourceClaim(t)
	due := f.source(t, claim)
	if due == nil {
		t.Fatal("the subscription was not due")
	}
	postgres.Exec(t, f.db, `UPDATE subscription SET expires_at = now() - interval '1 second' WHERE id = $1`, created.ID)

	if err := f.SourceFailed(t.Context(), claim, due.Subscription, model.FailureUnavailable, "unavailable", time.Minute); err != nil {
		t.Fatal(err)
	}
	requireEqual(t, f.get(t, created.ID).Failure, (*model.SourceFailure)(nil))
}
