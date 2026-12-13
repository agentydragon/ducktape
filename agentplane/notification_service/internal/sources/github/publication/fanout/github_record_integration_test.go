package fanout

import (
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// requireMailboxUntouched fails unless nothing was appended to the fixture's Session mailbox.
func (g githubFixture) requireMailboxUntouched(t *testing.T) {
	t.Helper()
	entries := g.entries(t, g.sessionID)
	if len(entries) != 0 {
		t.Fatalf("mailbox holds %d entries, want nothing", len(entries))
	}
	if got := len(g.mailbox.Requests()); got != 0 {
		t.Fatalf("%d events appended to the mailbox, want none", got)
	}
}

func (g githubFixture) claimHolder(t *testing.T, subscriptionID uuid.UUID) uuid.NullUUID {
	t.Helper()
	var holder uuid.NullUUID
	if err := g.db.QueryRowContext(t.Context(), `SELECT claim FROM subscription WHERE id = $1`, subscriptionID).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	return holder
}

func TestRecordingAPageDeliversItAndLeavesQuietSubscriptionIdle(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
	g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("comment"))
	// A failure from an earlier attempt ends with the next success.
	postgres.Exec(t, g.db, `
		UPDATE subscription SET error = 'rate limited', error_kind = 'rate_limited', error_since = now(), error_observed_at = now()
		WHERE id = $1`, sub.ID)
	claim := g.claimSubscription(t, sub.ID)

	step := g.prepare(t, sub)
	if err := g.record(t, claim, step); err != nil {
		t.Fatal(err)
	}

	g.requireDelivered(t, "comment")
	state := g.subscriptionState(t, sub.ID)
	if !state.lastSuccess.Valid || state.errorKind.Valid {
		t.Errorf("subscription state = %+v, want a success and no failure", state)
	}
	if state.nextAttempt.Valid {
		t.Errorf("next attempt = %v, want successful subscription idle", state.nextAttempt)
	}

	// A page with nothing in it records the look and appends nothing.
	empty := g.prepare(t, sub)
	if len(empty.Matched) != 0 {
		t.Fatalf("matched %d deliveries again", len(empty.Matched))
	}
	if err := g.record(t, claim, empty); err != nil {
		t.Fatal(err)
	}
	g.requireDelivered(t, "comment")
}

func TestWebhookMakesAnIdleGitHubSubscriptionDueAgain(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
	claim := g.claimSubscription(t, sub.ID)
	if err := g.reconcile(t, claim, sub); err != nil {
		t.Fatal(err)
	}
	if next := g.subscriptionState(t, sub.ID).nextAttempt; next.Valid {
		t.Fatalf("next attempt = %v after a quiet success, want idle", next)
	}

	g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("after idle"))
	if next := g.subscriptionState(t, sub.ID).nextAttempt; !next.Valid || next.Time.After(now()) {
		t.Fatalf("next attempt = %v after webhook ingress, want due now", next)
	}
	if err := g.reconcile(t, claim, sub); err != nil {
		t.Fatal(err)
	}
	g.requireDelivered(t, "after idle")
	if next := g.subscriptionState(t, sub.ID).nextAttempt; next.Valid {
		t.Errorf("next attempt = %v after webhook delivery, want idle", next)
	}
}

func TestRecordingDoesNothingForASubscriptionThatMovedOn(t *testing.T) {
	for name, change := range map[string]func(g githubFixture, t *testing.T, sub githubSubscription){
		"cancelled": func(g githubFixture, t *testing.T, sub githubSubscription) { g.cancel(t, sub.ID) },
		"renewed":   func(g githubFixture, t *testing.T, sub githubSubscription) { g.renew(t, sub.ID, 1, 7) },
		"expired": func(g githubFixture, t *testing.T, sub githubSubscription) {
			postgres.Exec(t, g.db, `UPDATE subscription SET expires_at = now() - interval '1 second' WHERE id = $1`, sub.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
			g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("comment"))
			claim := g.claimSubscription(t, sub.ID)
			step := g.prepare(t, sub)
			if len(step.Matched) != 1 {
				t.Fatalf("matched %d deliveries, want 1", len(step.Matched))
			}

			change(g, t, sub)
			changed := g.subscriptionState(t, sub.ID)
			if err := g.record(t, claim, step); err != nil {
				t.Fatal(err)
			}

			g.requireMailboxUntouched(t)
			after := g.subscriptionState(t, sub.ID)
			if after.lastSuccess.Valid || !after.nextAttempt.Time.Equal(changed.nextAttempt.Time) {
				t.Errorf("subscription state = %+v, want it left as %+v", after, changed)
			}
		})
	}
}

func TestRecordingNeedsTheClaimOfTheSubscription(t *testing.T) {
	for name, lose := range map[string]string{
		"taken over": `UPDATE subscription SET claim = gen_random_uuid() WHERE id = $1`,
		"expired":    `UPDATE subscription SET claim_until = now() - interval '1 second' WHERE id = $1`,
	} {
		t.Run(name, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
			g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("comment"))
			claim := g.claimSubscription(t, sub.ID)
			step := g.prepare(t, sub)
			postgres.Exec(t, g.db, lose, sub.ID)

			if err := g.record(t, claim, step); !errors.Is(err, subscriptionstore.ErrClaimLost) {
				t.Fatalf("recording = %v, want ErrClaimLost", err)
			}
			g.requireMailboxUntouched(t)
			if state := g.subscriptionState(t, sub.ID); state.lastSuccess.Valid {
				t.Errorf("last success = %v, want none recorded", state.lastSuccess)
			}
		})
	}
}

func TestIngressAfterTheSnapshotLeavesTheSubscriptionDueAtOnce(t *testing.T) {
	for name, deliverBefore := range map[string]bool{"a page with a match": true, "an empty page": false} {
		t.Run(name, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
			if deliverBefore {
				g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("first"))
			}
			claim := g.claimSubscription(t, sub.ID)
			step := g.prepare(t, sub)
			// Another receipt commits after the worker read the subscription.
			g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("second"))

			if err := g.record(t, claim, step); err != nil {
				t.Fatal(err)
			}

			// The snapshot's idle schedule must not overwrite what the ingress made due.
			if next := g.subscriptionState(t, sub.ID).nextAttempt; !next.Valid || next.Time.After(now()) {
				t.Errorf("next attempt = %v, want the subscription due at once", next)
			}
			if err := g.reconcile(t, claim, sub); err != nil {
				t.Fatal(err)
			}
			want := []string{"second"}
			if deliverBefore {
				want = []string{"first", "second"}
			}
			g.requireDelivered(t, want...)
			if next := g.subscriptionState(t, sub.ID).nextAttempt; next.Valid {
				t.Errorf("next attempt = %v after the queued delivery, want idle", next)
			}
		})
	}
}

func TestAPageReadUnderAFenceThatNoLongerHoldsIsNotRecorded(t *testing.T) {
	for name, invalidate := range map[string]func(g githubFixture, t *testing.T, step *githubStep){
		"the installation is suspended": func(g githubFixture, t *testing.T, _ *githubStep) {
			g.deliver(t, "installation", withAction("suspend"))
		},
		"the grant expires": func(g githubFixture, t *testing.T, _ *githubStep) {
			postgres.Exec(t, g.db, `UPDATE github_repository_access SET valid_until = now() WHERE app_id = $1`, g.app)
		},
		"the grant fails": func(g githubFixture, t *testing.T, _ *githubStep) {
			postgres.Exec(t, g.db, `
				UPDATE github_repository_access SET error = 'not installed', error_kind = 'access_denied', error_since = now(),
					error_observed_at = now(), valid_until = NULL WHERE app_id = $1`, g.app)
		},
		"the subject is refreshed again": func(g githubFixture, t *testing.T, _ *githubStep) {
			postgres.Exec(t, g.db, `UPDATE github_subject SET generation = generation + 1 WHERE repository_id = $1`, g.repository)
		},
		"the original base grant expired despite renewal": func(_ githubFixture, _ *testing.T, step *githubStep) {
			step.Fences[0].ValidUntil = now().Add(-time.Second)
		},
		"the original fork grant expired despite renewal": func(g githubFixture, t *testing.T, step *githubStep) {
			fork := g.validate(t, g.grant(t, g.installation+1, g.fork(1)))
			fork.ValidUntil = now().Add(-time.Second)
			step.Fences = append(step.Fences, fork)
		},
		"no grant was read": func(_ githubFixture, _ *testing.T, step *githubStep) { step.Fences = nil },
	} {
		t.Run(name, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
			g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("comment"))
			claim := g.claimSubscription(t, sub.ID)
			step := g.prepare(t, sub)
			postgres.Exec(t, g.db, `UPDATE subscription SET next_attempt = now() + interval '1 hour' WHERE id = $1`, sub.ID)

			invalidate(g, t, &step)
			if err := g.record(t, claim, step); err != nil {
				t.Fatal(err)
			}

			// Nothing is appended and no notice is made for the page; the subscription is looked at again at once,
			// and the worker keeps its claim.
			g.requireMailboxUntouched(t)
			state := g.subscriptionState(t, sub.ID)
			if state.lastSuccess.Valid || !state.nextAttempt.Valid || state.nextAttempt.Time.After(now()) {
				t.Errorf("subscription state = %+v, want no success and due at once", state)
			}
			if holder := g.claimHolder(t, sub.ID); !holder.Valid || holder.UUID != g.claimedBy {
				t.Errorf("claim = %v, want the worker's %s", holder, g.claimedBy)
			}
		})
	}
}

func TestAPageThatLapsesWhileItIsAppendedLeavesTheSubscriptionBehindIt(t *testing.T) {
	for name, lapse := range map[string]func(g githubFixture, t *testing.T, sub githubSubscription){
		"a grant expires": func(g githubFixture, t *testing.T, _ githubSubscription) {
			postgres.Exec(t, g.db, `UPDATE github_repository_access SET valid_until = now() - interval '1 second' WHERE app_id = $1`, g.app)
		},
		"the subscription expires": func(g githubFixture, t *testing.T, sub githubSubscription) {
			postgres.Exec(t, g.db, `UPDATE subscription SET expires_at = now() - interval '1 second' WHERE id = $1`, sub.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
			g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("first"))
			g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("second"))
			claim := g.claimSubscription(t, sub.ID)
			step := g.prepare(t, sub)
			if len(step.Matched) != 2 {
				t.Fatalf("matched %d deliveries, want 2", len(step.Matched))
			}
			g.mailbox.AfterAppend = func() { lapse(g, t, sub) }

			if err := g.record(t, claim, step); err != nil {
				t.Fatal(err)
			}

			if len(g.mailbox.Entries()) == 0 {
				t.Fatal("expected an accepted append before the lapse")
			}
			if state := g.subscriptionState(t, sub.ID); state.lastSuccess.Valid {
				t.Errorf("last success = %v, want none recorded", state.lastSuccess)
			}
			if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_subscription_delivery WHERE subscription_id = $1`, sub.ID); got != 0 {
				t.Errorf("%d deliveries recorded as given, want none", got)
			}
		})
	}
}

func TestGenerationChangeDuringSchedulingRollsBackOnlyTheCheckpoint(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
	g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("comment"))
	claim := g.claimSubscription(t, sub.ID)
	step := g.prepare(t, sub)
	// Move the generation after the initial checkpoint check, inside the scheduling write.
	postgres.Exec(t, g.db, `CREATE FUNCTION advance_generation() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN NEW.generation := NEW.generation + 1; RETURN NEW; END $$`)
	postgres.Exec(t, g.db, `CREATE TRIGGER advance_generation BEFORE UPDATE OF last_success_at ON subscription
		FOR EACH ROW EXECUTE FUNCTION advance_generation()`)

	var deferred *githubstate.RefreshDeferredError
	if err := g.record(t, claim, step); !errors.As(err, &deferred) {
		t.Fatalf("record = %v, want deferral", err)
	}
	g.requireDelivered(t, "comment")
	if g.subscriptionState(t, sub.ID).lastSuccess.Valid {
		t.Fatal("stale checkpoint recorded a success")
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_subscription_delivery WHERE subscription_id = $1`, sub.ID); got != 0 {
		t.Fatalf("stale checkpoint recorded %d deliveries", got)
	}
	postgres.Exec(t, g.db, `DROP TRIGGER advance_generation ON subscription`)
	if err := g.record(t, claim, step); err != nil {
		t.Fatal(err)
	}
	g.requireDelivered(t, "comment")
	if !g.subscriptionState(t, sub.ID).lastSuccess.Valid {
		t.Fatal("retry did not checkpoint the accepted delivery")
	}
}

func TestDeliveryAlreadyRecordedIsNotRecordedAgain(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7},
		githubmodel.EventFilter{Event: githubmodel.EventIssueComment}), "follow")
	delivery := g.deliver(t, string(githubmodel.EventIssueComment), onPullRequest(7), withAction("created"), labelled("recorded"))
	_, position := g.storedDelivery(t, g.app, delivery.DeliveryID)
	postgres.Exec(t, g.db, `INSERT INTO github_subscription_delivery (subscription_id, delivery_position) VALUES ($1, $2)`, sub.ID, position)

	g.reconcileAll(t, sub)
	g.requireDelivered(t)

	g.deliver(t, string(githubmodel.EventIssueComment), onPullRequest(7), withAction("created"), labelled("control"))
	g.reconcileAll(t, sub)
	g.requireDelivered(t, "control")
}

func TestAMailboxThatRefusesTheAppendLeavesTheSubscriptionBehindUntilItAccepts(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
	g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("comment"))
	claim := g.claimSubscription(t, sub.ID)

	g.mailbox.Fail(status.Error(codes.Unavailable, "dispatcher is rolling"))
	failure := requireProviderError(t, g.reconcile(t, claim, sub))
	if failure.Kind != model.FailureUnavailable {
		t.Errorf("failure = %+v, want unavailable, which is retried", failure)
	}
	g.requireDelivered(t)
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_subscription_delivery WHERE subscription_id = $1`, sub.ID); got != 0 {
		t.Errorf("%d deliveries recorded as given, want none", got)
	}

	g.mailbox.Fail(nil)
	if err := g.reconcile(t, claim, sub); err != nil {
		t.Fatal(err)
	}
	g.requireDelivered(t, "comment")
}

func requireProviderError(t *testing.T, err error) *sources.ProviderError {
	t.Helper()
	var failure *sources.ProviderError
	if !errors.As(err, &failure) {
		t.Fatalf("error = %v, want a *sources.ProviderError", err)
	}
	return failure
}
