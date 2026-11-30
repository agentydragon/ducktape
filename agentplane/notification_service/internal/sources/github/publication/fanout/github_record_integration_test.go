package fanout

import (
	"errors"
	"testing"
	"time"

	inboxstore "github.com/agentydragon/ducktape/agentplane/notification_service/internal/inbox"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// requireInboxUntouched fails unless nothing was appended to the fixture's inbox.
func (g githubFixture) requireInboxUntouched(t *testing.T) {
	t.Helper()
	page := g.read(t, g.inbox, 0)
	if len(page.Entries) != 0 || page.Inbox.LastCursor != 0 || page.Notice != nil {
		t.Fatalf("inbox holds %d entries up to cursor %d, notice %v, want nothing", len(page.Entries), page.Inbox.LastCursor, page.Notice)
	}
	if got := len(g.mailbox.Requests()); got != 0 {
		t.Fatalf("%d events appended to the mailbox, want none", got)
	}
}

func (g githubFixture) inboxUpdatedAt(t *testing.T) time.Time {
	t.Helper()
	var updated time.Time
	if err := g.db.QueryRowContext(t.Context(), `SELECT updated_at FROM inbox WHERE id = $1`, g.inbox).Scan(&updated); err != nil {
		t.Fatal(err)
	}
	return updated
}

func (g githubFixture) claimHolder(t *testing.T) uuid.NullUUID {
	t.Helper()
	var holder uuid.NullUUID
	if err := g.db.QueryRowContext(t.Context(), `SELECT claim FROM inbox WHERE id = $1`, g.inbox).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	return holder
}

func TestRecordingAPageDeliversItAndLeavesQuietSubscriptionIdle(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
	g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("comment"))
	// A failure from an earlier attempt ends with the next success.
	g.exec(t, `
		UPDATE subscription SET error = 'rate limited', error_kind = 'rate_limited', error_since = now(), error_observed_at = now()
		WHERE id = $1`, sub.ID)
	g.exec(t, `UPDATE inbox SET updated_at = now() - interval '1 hour' WHERE id = $1`, g.inbox)
	before := g.inboxUpdatedAt(t)
	claim := g.claimInbox(t, g.inbox)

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
	// A webhook delivery goes to the mailbox, so the inbox has nothing to be woken for.
	if after := g.inboxUpdatedAt(t); !after.Equal(before) {
		t.Errorf("inbox updated at %v, want it left at %v", after, before)
	}

	// A page with nothing in it records the look and leaves the inbox alone.
	g.exec(t, `UPDATE inbox SET updated_at = now() - interval '1 hour' WHERE id = $1`, g.inbox)
	before = g.inboxUpdatedAt(t)
	empty := g.prepare(t, sub)
	if len(empty.Matched) != 0 {
		t.Fatalf("matched %d deliveries again", len(empty.Matched))
	}
	if err := g.record(t, claim, empty); err != nil {
		t.Fatal(err)
	}
	if after := g.inboxUpdatedAt(t); !after.Equal(before) {
		t.Errorf("inbox updated at %v, want it left at %v", after, before)
	}
	g.requireDelivered(t, "comment")
}

func TestWebhookMakesAnIdleGitHubSubscriptionDueAgain(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
	claim := g.claimInbox(t, g.inbox)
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
			g.exec(t, `UPDATE subscription SET expires_at = now() - interval '1 second' WHERE id = $1`, sub.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
			g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("comment"))
			claim := g.claimInbox(t, g.inbox)
			step := g.prepare(t, sub)
			if len(step.Matched) != 1 {
				t.Fatalf("matched %d deliveries, want 1", len(step.Matched))
			}

			change(g, t, sub)
			changed := g.subscriptionState(t, sub.ID)
			if err := g.record(t, claim, step); err != nil {
				t.Fatal(err)
			}

			g.requireInboxUntouched(t)
			after := g.subscriptionState(t, sub.ID)
			if after.lastSuccess.Valid || !after.nextAttempt.Time.Equal(changed.nextAttempt.Time) {
				t.Errorf("subscription state = %+v, want it left as %+v", after, changed)
			}
		})
	}
}

func TestRecordingNeedsTheClaimOfTheInbox(t *testing.T) {
	for name, lose := range map[string]string{
		"taken over": `UPDATE inbox SET claim = gen_random_uuid() WHERE id = $1`,
		"expired":    `UPDATE inbox SET claim_until = now() - interval '1 second' WHERE id = $1`,
		"retired":    `UPDATE inbox SET retired = true WHERE id = $1`,
	} {
		t.Run(name, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
			g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("comment"))
			claim := g.claimInbox(t, g.inbox)
			step := g.prepare(t, sub)
			g.exec(t, lose, g.inbox)

			if err := g.record(t, claim, step); !errors.Is(err, inboxstore.ErrClaimLost) {
				t.Fatalf("recording = %v, want ErrClaimLost", err)
			}
			g.requireInboxUntouched(t)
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
			claim := g.claimInbox(t, g.inbox)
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
			g.exec(t, `UPDATE github_repository_access SET valid_until = now() WHERE app_id = $1`, g.app)
		},
		"the grant fails": func(g githubFixture, t *testing.T, _ *githubStep) {
			g.exec(t, `
				UPDATE github_repository_access SET error = 'not installed', error_kind = 'access_denied', error_since = now(),
					error_observed_at = now(), valid_until = NULL WHERE app_id = $1`, g.app)
		},
		"the subject is refreshed again": func(g githubFixture, t *testing.T, _ *githubStep) {
			g.exec(t, `UPDATE github_subject SET generation = generation + 1 WHERE repository_id = $1`, g.repository)
		},
		"the repair is due": func(_ githubFixture, _ *testing.T, step *githubStep) { step.RepairAt = now().Add(-time.Second) },
		"no grant was read": func(_ githubFixture, _ *testing.T, step *githubStep) { step.Fences = nil },
	} {
		t.Run(name, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
			g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("comment"))
			claim := g.claimInbox(t, g.inbox)
			step := g.prepare(t, sub)
			g.exec(t, `UPDATE subscription SET next_attempt = now() + interval '1 hour' WHERE id = $1`, sub.ID)

			invalidate(g, t, &step)
			if err := g.record(t, claim, step); err != nil {
				t.Fatal(err)
			}

			// Nothing is appended and no notice is made for the page; the subscription is looked at again at once,
			// and the worker keeps its claim.
			g.requireInboxUntouched(t)
			state := g.subscriptionState(t, sub.ID)
			if state.lastSuccess.Valid || !state.nextAttempt.Valid || state.nextAttempt.Time.After(now()) {
				t.Errorf("subscription state = %+v, want no success and due at once", state)
			}
			if holder := g.claimHolder(t); !holder.Valid || holder.UUID != g.claimedBy {
				t.Errorf("claim = %v, want the worker's %s", holder, g.claimedBy)
			}
		})
	}
}

// A page read under grants or a subscription that lapse while it is appended is appended anyway, which is safe
// because appending is idempotent, but the subscription is not moved past it.
func TestAPageThatLapsesWhileItIsAppendedLeavesTheSubscriptionBehindIt(t *testing.T) {
	for name, lapse := range map[string]func(g githubFixture, t *testing.T){
		"a grant expires": func(g githubFixture, t *testing.T) {
			g.exec(t, `UPDATE github_repository_access SET valid_until = now() - interval '1 second' WHERE app_id = $1`, g.app)
		},
		"the subscription expires": func(g githubFixture, t *testing.T) {
			g.exec(t, `UPDATE subscription SET expires_at = now() - interval '1 second' WHERE session_id = (SELECT session_id FROM inbox WHERE id = $1)`, g.inbox)
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
			g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("first"))
			g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("second"))
			claim := g.claimInbox(t, g.inbox)
			step := g.prepare(t, sub)
			if len(step.Matched) != 2 {
				t.Fatalf("matched %d deliveries, want 2", len(step.Matched))
			}
			g.mailbox.AfterAppend = func() { lapse(g, t) }

			if err := g.record(t, claim, step); err != nil {
				t.Fatal(err)
			}

			if state := g.subscriptionState(t, sub.ID); state.lastSuccess.Valid {
				t.Errorf("last success = %v, want none recorded", state.lastSuccess)
			}
			if got := g.count(t, `SELECT count(*) FROM github_subscription_delivery WHERE subscription_id = $1`, sub.ID); got != 0 {
				t.Errorf("%d deliveries recorded as given, want none", got)
			}
		})
	}
}

func TestDeliveryAlreadyRecordedIsNotRecordedAgain(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7},
		githubmodel.EventFilter{Event: githubmodel.EventIssueComment}), "follow")
	delivery := g.deliver(t, string(githubmodel.EventIssueComment), onPullRequest(7), withAction("created"), labelled("recorded"))
	_, position := g.storedDelivery(t, g.app, delivery.DeliveryID)
	g.exec(t, `INSERT INTO github_subscription_delivery (subscription_id, delivery_position) VALUES ($1, $2)`, sub.ID, position)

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
	claim := g.claimInbox(t, g.inbox)

	g.mailbox.Fail(status.Error(codes.Unavailable, "dispatcher is rolling"))
	failure := requireProviderError(t, g.reconcile(t, claim, sub))
	if failure.Kind != model.FailureUnavailable {
		t.Errorf("failure = %+v, want unavailable, which is retried", failure)
	}
	g.requireDelivered(t)
	if got := g.count(t, `SELECT count(*) FROM github_subscription_delivery WHERE subscription_id = $1`, sub.ID); got != 0 {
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
