package inbox

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/storagecodec"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/google/uuid"
)

// eventsThrough is the events of an Action request with sequences first through last.
func eventsThrough(first, last int64) []storagecodec.ActionEvent {
	var events []storagecodec.ActionEvent
	for sequence := first; sequence <= last; sequence++ {
		events = append(events, storagecodec.ActionEvent{
			Sequence: sequence, State: action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING, At: time.Date(2026, 10, 20, 3, 56, 3, 0, time.UTC),
		})
	}
	return events
}

// dueOf is the subscription as a read of its source finds it, before anything is recorded.
func dueOf(subscription Subscription) DueSubscription {
	return DueSubscription{Subscription: subscription, SourceState: sourceadapter.ActionsDueState{AfterSequence: ptr(int64(0))}}
}

func (f fixture) progress(claim Claim, subscription Subscription, through int64) error {
	return f.RecordActionProgress(context.Background(), claim, dueOf(subscription), through)
}

func (f fixture) mustProgress(t *testing.T, claim Claim, subscription Subscription, through int64) {
	t.Helper()
	if err := f.progress(claim, subscription, through); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) nextAttempt(t *testing.T, id uuid.UUID) time.Time {
	t.Helper()
	var next time.Time
	if err := f.db.QueryRowContext(t.Context(), `SELECT next_attempt FROM subscription WHERE id = $1`, id).Scan(&next); err != nil {
		t.Fatal(err)
	}
	return next
}

func (f fixture) actionsAfterSequence(t *testing.T, id uuid.UUID) int64 {
	t.Helper()
	var sequence int64
	if err := f.db.QueryRowContext(t.Context(), `SELECT actions_after_sequence FROM subscription WHERE id = $1`, id).Scan(&sequence); err != nil {
		t.Fatal(err)
	}
	return sequence
}

func TestRecordActionProgressMovesTheSubscriptionOnAndSchedulesTheNextRead(t *testing.T) {
	f := newClaimFixture(t)
	subscription := f.subscribe(t, f.body("first"))
	claim := f.sourceClaim(t)
	due := f.source(t, claim)
	if due == nil {
		t.Fatal("the new subscription is not due")
	}

	before := time.Now()
	if err := f.RecordActionProgress(t.Context(), claim, *due, 3); err != nil {
		t.Fatal(err)
	}
	after := time.Now()

	requireEqual(t, f.actionsAfterSequence(t, subscription.ID), int64(3))
	requireBetween(t, "last_success_at", f.get(t, subscription.ID).LastSuccessAt, before, after)
	// The request is read again in five seconds, not at once.
	next := f.nextAttempt(t, subscription.ID)
	requireBetween(t, "next_attempt", &next, before.Add(actionsReadInterval), after.Add(actionsReadInterval))
	if due := f.source(t, claim); due != nil {
		t.Errorf("subscription %s is due again at once", due.ID)
	}
	f.makeDue(t, f.inboxID(t, subscription.SessionID))
	f.exec(t, `UPDATE subscription SET next_attempt = now() WHERE id = $1`, subscription.ID)
	due = f.source(t, f.sourceClaim(t))
	if due == nil {
		t.Fatal("the subscription is not due once its wait is over")
	}
	requireEqual(t, due.SourceState, sourceadapter.ActionsDueState{AfterSequence: ptr(int64(3))})
}

func TestRecordActionProgressNeverMovesTheSequenceBack(t *testing.T) {
	f := newClaimFixture(t)
	subscription := f.subscribe(t, f.body("first"))
	claim := f.sourceClaim(t)

	f.mustProgress(t, claim, subscription, 5)
	// A read that began before the first was recorded finishes with what it saw.
	f.mustProgress(t, claim, subscription, 3)
	f.mustProgress(t, claim, subscription, 0)

	requireEqual(t, f.actionsAfterSequence(t, subscription.ID), int64(5))
}

func TestRecordActionProgressLeavesASubscriptionThatChangedSinceItWasRead(t *testing.T) {
	for name, change := range map[string]func(f fixture, t *testing.T, subscription Subscription){
		"cancelled": func(f fixture, t *testing.T, subscription Subscription) { f.cancel(t, subscription.ID) },
		"expired": func(f fixture, t *testing.T, subscription Subscription) {
			f.exec(t, `UPDATE subscription SET expires_at = now() - interval '1 second' WHERE id = $1`, subscription.ID)
		},
		"renewed": func(f fixture, t *testing.T, subscription Subscription) {
			f.renew(t, subscription.ID, subscription.Version, 14)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newClaimFixture(t)
			subscription := f.subscribe(t, f.body("first"))
			claim := f.sourceClaim(t)
			change(f, t, subscription)
			f.exec(t, `UPDATE subscription SET next_attempt = now() - interval '1 minute' WHERE id = $1`, subscription.ID)
			stored := f.nextAttempt(t, subscription.ID)

			f.mustProgress(t, claim, subscription, 3)

			requireEqual(t, f.actionsAfterSequence(t, subscription.ID), int64(0))
			requireEqual(t, f.get(t, subscription.ID).LastSuccessAt, (*time.Time)(nil))
			requireEqual(t, f.nextAttempt(t, subscription.ID), stored)
		})
	}
}

func TestRecordActionProgressIsFencedOnTheClaim(t *testing.T) {
	for name, lose := range map[string]func(f fixture, t *testing.T, subscription Subscription){
		"taken over": func(f fixture, t *testing.T, subscription Subscription) {
			f.exec(t, `UPDATE inbox SET claim = $2 WHERE id = $1`, f.inboxID(t, subscription.SessionID), uuid.New())
		},
		"lease ended": func(f fixture, t *testing.T, subscription Subscription) {
			f.exec(t, `UPDATE inbox SET claim_until = now() - interval '1 second' WHERE id = $1`, f.inboxID(t, subscription.SessionID))
		},
		"inbox retired": func(f fixture, t *testing.T, subscription Subscription) {
			f.exec(t, `UPDATE inbox SET retired = true WHERE id = $1`, f.inboxID(t, subscription.SessionID))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newClaimFixture(t)
			subscription := f.subscribe(t, f.body("first"))
			claim := f.sourceClaim(t)
			lose(f, t, subscription)

			if err := f.progress(claim, subscription, 2); !errors.Is(err, ErrClaimLost) {
				t.Fatalf("error = %v, want ErrClaimLost", err)
			}
			requireEqual(t, f.actionsAfterSequence(t, subscription.ID), int64(0))
		})
	}
}

func TestRecordActionProgressClearsTheFailureOfItsSubscriptionAlone(t *testing.T) {
	f := newClaimFixture(t)
	first := f.subscribe(t, f.body("first"))
	second := f.subscribe(t, f.body("second"))
	claim := f.sourceClaim(t)
	for _, subscription := range []Subscription{first, second} {
		if err := f.SourceFailed(t.Context(), claim, subscription, model.FailureRateLimited, "HTTP 429", time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	untouched := f.get(t, second.ID)

	before := time.Now()
	f.mustProgress(t, claim, first, 0)
	after := time.Now()

	recovered := f.get(t, first.ID)
	requireEqual(t, recovered.Failure, (*model.SourceFailure)(nil))
	requireEqual(t, recovered.RetryAt, (*time.Time)(nil))
	requireBetween(t, "last_success_at", recovered.LastSuccessAt, before, after)
	requireEqual(t, f.get(t, second.ID), untouched)
}
