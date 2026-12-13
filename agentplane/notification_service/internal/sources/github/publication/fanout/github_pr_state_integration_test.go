package fanout

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	githubtesting "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/testing"

	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
)

func prStateObservationEntries(t *testing.T, entries []githubtesting.Entry) []githubtesting.Entry {
	t.Helper()
	var observations []githubtesting.Entry
	for _, entry := range entries {
		if event, ok := entry.Event.(githubmodel.ObservationEvent); ok &&
			(event.Event == githubmodel.EventPullRequest || event.Event == githubmodel.EventPullRequestReview) {
			observations = append(observations, entry)
		}
	}
	return observations
}

func testPRReview(id int64, state githubmodel.ReviewState, sha string) githubmodel.ReviewObservation {
	return githubmodel.ReviewObservation{
		ID: id, Reviewer: githubmodel.Reviewer{ID: 41, Login: "reviewer"}, State: state,
		CommitSHA: sha, Body: "review body", HTMLURL: "https://github.com/test-owner/test-repo/pull/7#pullrequestreview-" + fmt.Sprint(id),
	}
}

func (g githubFixture) pollReviews(t *testing.T, subject githubstate.SubjectKey, reviews []githubmodel.ReviewObservation) {
	t.Helper()
	key := githubstate.ReviewRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: subject}
	lease, err := g.state.Acquire(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if lease == nil {
		postgres.Exec(t, g.db, `UPDATE github_review_refresh SET last_success_at = now() - interval '11 minutes',
			next_attempt = NULL, claim = NULL, claim_until = NULL
			WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3 AND subject_key = $4`,
			g.app, g.installation, subject.RepositoryID, subject.Key)
		lease, err = g.state.Acquire(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
	}
	if lease == nil {
		t.Fatal("review refresh did not acquire after its durable deadline was advanced")
	}
	if err := g.state.CompleteReviews(t.Context(), *lease, []githubstate.AccessFence{g.validate(t, g.access())}, reviews); err != nil {
		t.Fatal(err)
	}
}

func reviewDelivery(g githubFixture, number int64, observation githubmodel.ReviewObservation, action string) githubstate.Ingest {
	observation.Action = &action
	ingest := g.delivery(string(githubmodel.EventPullRequestReview), withAction(action), onPullRequest(number))
	ingest.Review = &githubstate.PRReviewObservation{PullRequestNumber: number, Review: observation}
	return ingest
}

func lifecycleDelivery(g githubFixture, number int64, state githubmodel.PullRequestState, head, baseRef, action string) githubstate.Ingest {
	observation := githubmodel.PRLifecycleObservation{
		PullRequestNumber: number, State: state, HeadSHA: head, BaseRef: baseRef, Action: &action,
	}
	ingest := g.delivery(string(githubmodel.EventPullRequest), withAction(action), onPullRequest(number))
	ingest.Lifecycle = &observation
	return ingest
}

func TestGitHubPRReviewPollAndWebhookDeduplicateInEitherOrderAndSnapshotLateSubscribers(t *testing.T) {
	for _, webhookFirst := range []bool{true, false} {
		name := "poll first"
		if webhookFirst {
			name = "webhook first"
		}
		t.Run(name, func(t *testing.T) {
			g := newGitHubFixture(t)
			source := g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{Event: githubmodel.EventPullRequestReview})
			first := g.follow(t, source, "review-first")
			second := g.follow(t, source, "review-second")
			g.observePullRequest(t, first, githubmodel.PullRequestObservation{
				BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
				State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
			})

			review := testPRReview(7001, githubmodel.ReviewApproved, commitB) // A review may refer to an older head.
			if webhookFirst {
				g.ingest(t, reviewDelivery(g, 7, review, "submitted"))
				g.pollReviews(t, first.Subject, []githubmodel.ReviewObservation{review})
			} else {
				g.pollReviews(t, first.Subject, []githubmodel.ReviewObservation{review})
				g.ingest(t, reviewDelivery(g, 7, review, "submitted"))
			}

			if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_pr_state_event WHERE app_id = $1 AND event = 'pull_request_review'`, g.app); got != 1 {
				t.Fatalf("normalized review transitions = %d, want one", got)
			}
			g.reconcileSubscription(t, first)
			g.reconcileSubscription(t, second)
			entries := prStateObservationEntries(t, g.entries(t, g.sessionID))
			if len(entries) != 1 {
				t.Fatalf("shared mailbox review observations = %d, want one", len(entries))
			}
			if !slices.Contains(entries[0].SubscriptionIDs, first.ID) || !slices.Contains(entries[0].SubscriptionIDs, second.ID) {
				t.Errorf("shared observation subscriptions = %v, want both subscribers", entries[0].SubscriptionIDs)
			}
			var payload githubmodel.ReviewObservation
			if err := json.Unmarshal(entries[0].Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if payload.ID != review.ID || payload.CommitSHA != commitB || payload.State != githubmodel.ReviewApproved {
				t.Errorf("review observation = %+v, want review on its original commit", payload)
			}

			late := g.followIn(t, "late-review-observer", source, "review-late")
			g.reconcileSubscription(t, late)
			lateEntries := prStateObservationEntries(t, g.entries(t, late.SessionID))
			if len(lateEntries) != 1 {
				t.Fatalf("late current review snapshot = %d, want one", len(lateEntries))
			}
			if got, want := lateEntries[0].Event.(githubmodel.ObservationEvent).Sequence,
				entries[0].Event.(githubmodel.ObservationEvent).Sequence; got != want {
				t.Errorf("late snapshot sequence = %d, want current sequence %d", got, want)
			}
		})
	}
}

func TestGitHubPRReviewDismissalTransitionsAndActionFilters(t *testing.T) {
	g := newGitHubFixture(t)
	submittedSource := g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{
		Event: githubmodel.EventPullRequestReview, Actions: []string{"submitted"},
	})
	dismissedSource := g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{
		Event: githubmodel.EventPullRequestReview, Actions: []string{"dismissed"},
	})
	submitted := g.follow(t, submittedSource, "submitted-review")
	dismissed := g.follow(t, dismissedSource, "dismissed-review")
	g.observePullRequest(t, submitted, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	})

	approved := testPRReview(7002, githubmodel.ReviewApproved, commitB)
	g.pollReviews(t, submitted.Subject, []githubmodel.ReviewObservation{approved})
	g.reconcileSubscription(t, submitted)
	g.reconcileSubscription(t, dismissed)
	if got := len(prStateObservationEntries(t, g.entries(t, g.sessionID))); got != 1 {
		t.Fatalf("submitted-only review observations after approval = %d, want one", got)
	}

	dismissal := testPRReview(7002, githubmodel.ReviewDismissed, commitB)
	g.pollReviews(t, submitted.Subject, []githubmodel.ReviewObservation{dismissal})
	g.reconcileSubscription(t, submitted)
	g.reconcileSubscription(t, dismissed)
	entries := prStateObservationEntries(t, g.entries(t, g.sessionID))
	if len(entries) != 2 {
		t.Fatalf("review state transitions = %d, want approved and dismissed", len(entries))
	}
	var dismissedCount, submittedCount int
	for _, entry := range entries {
		var review githubmodel.ReviewObservation
		if err := json.Unmarshal(entry.Payload, &review); err != nil {
			t.Fatal(err)
		}
		if review.State == githubmodel.ReviewDismissed {
			dismissedCount++
			if !slices.Contains(entry.SubscriptionIDs, dismissed.ID) || slices.Contains(entry.SubscriptionIDs, submitted.ID) {
				t.Errorf("dismissed transition subscriptions = %v, want dismissed-only", entry.SubscriptionIDs)
			}
		} else if review.State == githubmodel.ReviewApproved {
			submittedCount++
			if !slices.Contains(entry.SubscriptionIDs, submitted.ID) || slices.Contains(entry.SubscriptionIDs, dismissed.ID) {
				t.Errorf("submitted transition subscriptions = %v, want submitted-only", entry.SubscriptionIDs)
			}
		}
		if review.CommitSHA != commitB {
			t.Errorf("review commit SHA = %q, want original commit %q", review.CommitSHA, commitB)
		}
	}
	if submittedCount != 1 || dismissedCount != 1 {
		t.Errorf("review transitions submitted=%d dismissed=%d, want one each", submittedCount, dismissedCount)
	}

	late := g.followIn(t, "dismissed-review-current", g.source(githubmodel.PullRequestSubject{Number: 7},
		githubmodel.EventFilter{Event: githubmodel.EventPullRequestReview}), "dismissed-current")
	g.reconcileSubscription(t, late)
	lateEntries := prStateObservationEntries(t, g.entries(t, late.SessionID))
	if len(lateEntries) != 1 {
		t.Fatalf("late review current snapshot = %d, want one current fact", len(lateEntries))
	}
	var current githubmodel.ReviewObservation
	if err := json.Unmarshal(lateEntries[0].Payload, &current); err != nil {
		t.Fatal(err)
	}
	if current.State != githubmodel.ReviewDismissed || current.CommitSHA != commitB {
		t.Errorf("late current review = %+v, want dismissed review on original commit", current)
	}
}

func TestGitHubPRReviewDescriptionChangesDoNotAdvanceOrRewriteObservation(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7},
		githubmodel.EventFilter{Event: githubmodel.EventPullRequestReview}), "review-description-dedup")
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	})
	review := testPRReview(7010, githubmodel.ReviewApproved, commitB)
	g.pollReviews(t, sub.Subject, []githubmodel.ReviewObservation{review})

	var firstSequence int64
	var firstBody, firstLogin string
	if err := g.db.QueryRowContext(t.Context(), `SELECT last_sequence, payload->>'body', payload#>>'{reviewer,login}'
		FROM github_pr_state_current WHERE app_id = $1 AND repository_id = $2 AND event = 'pull_request_review' AND entity_id = $3`,
		g.app, g.repository, review.ID).Scan(&firstSequence, &firstBody, &firstLogin); err != nil {
		t.Fatal("read first review projection:", err)
	}

	descriptiveChange := review
	descriptiveChange.Reviewer.Login = "renamed-login"
	descriptiveChange.Body = "edited review text"
	g.pollReviews(t, sub.Subject, []githubmodel.ReviewObservation{descriptiveChange})

	var nextSequence int64
	var nextBody, nextLogin string
	if err := g.db.QueryRowContext(t.Context(), `SELECT last_sequence, payload->>'body', payload#>>'{reviewer,login}'
		FROM github_pr_state_current WHERE app_id = $1 AND repository_id = $2 AND event = 'pull_request_review' AND entity_id = $3`,
		g.app, g.repository, review.ID).Scan(&nextSequence, &nextBody, &nextLogin); err != nil {
		t.Fatal("read deduplicated review projection:", err)
	}
	if nextSequence != firstSequence || nextBody != firstBody || nextLogin != firstLogin {
		t.Errorf("description-only refresh changed current row: sequence %d->%d, body %q->%q, login %q->%q",
			firstSequence, nextSequence, firstBody, nextBody, firstLogin, nextLogin)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_pr_state_event
		WHERE app_id = $1 AND repository_id = $2 AND event = 'pull_request_review' AND pull_request_number = 7`,
		g.app, g.repository); got != 1 {
		t.Errorf("description-only review transitions = %d, want one", got)
	}
}

func TestGitHubPRLifecyclePollProjectsCloseAndReopenActions(t *testing.T) {
	g := newGitHubFixture(t)
	source := g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{
		Event: githubmodel.EventPullRequest, Actions: []string{"closed", "reopened"},
	})
	sub := g.follow(t, source, "close-reopen-pr")
	open := githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	}
	g.observePullRequest(t, sub, open)
	closed := open
	closed.State = githubmodel.PullRequestClosed
	g.observePullRequest(t, sub, closed)
	g.observePullRequest(t, sub, open)
	g.reconcileSubscription(t, sub)

	entries := prStateObservationEntries(t, g.entries(t, sub.SessionID))
	if len(entries) != 2 {
		t.Fatalf("close and reopen lifecycle entries = %d, want two", len(entries))
	}
	wantActions := []string{"closed", "reopened"}
	for i, entry := range entries {
		var lifecycle githubmodel.PRLifecycleObservation
		if err := json.Unmarshal(entry.Payload, &lifecycle); err != nil {
			t.Fatal("decode lifecycle payload:", err)
		}
		if lifecycle.Action == nil || *lifecycle.Action != wantActions[i] {
			t.Errorf("lifecycle entry %d action = %v, want %q", i, lifecycle.Action, wantActions[i])
		}
	}
	var state, action, headSHA, baseRef string
	if err := g.db.QueryRowContext(t.Context(), `SELECT pr_state, action, head_sha, base_ref
		FROM github_pr_state_current WHERE app_id = $1 AND repository_id = $2 AND event = 'pull_request' AND entity_id = 7`,
		g.app, g.repository).Scan(&state, &action, &headSHA, &baseRef); err != nil {
		t.Fatal("read typed lifecycle current row:", err)
	}
	if state != "OPEN" || action != "reopened" || headSHA != commitA || baseRef != "main" {
		t.Errorf("typed lifecycle current row = state %q action %q head %q base %q", state, action, headSHA, baseRef)
	}
}

func TestGitHubPRLifecyclePollRecoveryPreservesRealActions(t *testing.T) {
	g := newGitHubFixture(t)
	closedSource := g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{
		Event: githubmodel.EventPullRequest, Actions: []string{"closed"},
	})
	closed := g.followIn(t, "closed-pr", closedSource, "closed-pr")
	g.observePullRequest(t, closed, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	})
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_pr_state_event WHERE repository_id = $1 AND pull_request_number = 7`, g.repository); got != 0 {
		t.Fatalf("initial API OPEN state emitted %d lifecycle events, want quiet baseline", got)
	}

	// The poll catches a close whose webhook was missed and infers the action from the prior OPEN state.
	g.observePullRequest(t, closed, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestClosed, Mergeability: githubmodel.MergeabilityUnknown,
	})
	g.ingest(t, lifecycleDelivery(g, 7, githubmodel.PullRequestClosed, commitA, "main", "closed"))
	g.reconcileSubscription(t, closed)
	closedEntries := prStateObservationEntries(t, g.entries(t, closed.SessionID))
	if len(closedEntries) != 1 {
		t.Fatalf("recovered closed lifecycle entries = %d, want one", len(closedEntries))
	}
	var closedPayload githubmodel.PRLifecycleObservation
	if err := json.Unmarshal(closedEntries[0].Payload, &closedPayload); err != nil {
		t.Fatal(err)
	}
	if closedPayload.State != githubmodel.PullRequestClosed || closedPayload.Action == nil || *closedPayload.Action != "closed" {
		t.Errorf("recovered lifecycle payload = %+v, want closed action", closedPayload)
	}

	// A same-state reopened webhook after an initial OPEN baseline is not represented by a transition,
	// so its real action remains available to an action-filtered subscriber.
	reopenedSource := g.source(githubmodel.PullRequestSubject{Number: 8}, githubmodel.EventFilter{
		Event: githubmodel.EventPullRequest, Actions: []string{"reopened"},
	})
	reopened := g.followIn(t, "reopened-pr", reopenedSource, "reopened-pr")
	g.observePullRequest(t, reopened, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitC, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	})
	g.ingest(t, lifecycleDelivery(g, 8, githubmodel.PullRequestOpen, commitC, "main", "reopened"))
	g.reconcileSubscription(t, reopened)
	if got := len(prStateObservationEntries(t, g.entries(t, reopened.SessionID))); got != 0 {
		t.Errorf("same-state reopened generated observations = %d, want zero", got)
	}
	var reopenedRaw int
	for _, entry := range g.mailboxEntries(t) {
		if webhookEvent(t, entry) == string(githubmodel.EventPullRequest) && slices.Contains(entry.SubscriptionIDs, reopened.ID.String()) {
			reopenedRaw++
		}
	}
	if reopenedRaw != 1 {
		t.Errorf("uncovered reopened raw actions = %d, want one", reopenedRaw)
	}
}

func TestGitHubReviewLeaseIsFencedByPRChangeAndInstallationRevocation(t *testing.T) {
	for _, test := range []struct {
		name string
		act  func(*testing.T, githubFixture, githubSubscription)
	}{
		{
			name: "pull request lifecycle change",
			act: func(t *testing.T, g githubFixture, sub githubSubscription) {
				g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
					BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
					State: githubmodel.PullRequestClosed, Mergeability: githubmodel.MergeabilityUnknown,
				})
			},
		},
		{
			name: "installation access revoked",
			act: func(t *testing.T, g githubFixture, _ githubSubscription) {
				g.deliver(t, "installation", withAction("removed"))
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{Event: githubmodel.EventPullRequestReview}), "fenced-reviews")
			g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
				BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
				State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
			})
			key := githubstate.ReviewRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: sub.Subject}
			lease, err := g.state.Acquire(t.Context(), key)
			if err != nil || lease == nil {
				t.Fatalf("review lease = %v, %v", lease, err)
			}
			test.act(t, g, sub)
			err = g.state.CompleteReviews(t.Context(), *lease, []githubstate.AccessFence{g.validate(t, g.access())}, []githubmodel.ReviewObservation{testPRReview(7003, githubmodel.ReviewApproved, commitB)})
			var deferred *githubstate.RefreshDeferredError
			if !errors.As(err, &deferred) {
				t.Fatalf("stale review success error = %v, want deferred write fence", err)
			}
			if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_pr_state_event
				WHERE app_id = $1 AND repository_id = $2 AND pull_request_number = $3 AND event = 'pull_request_review'`,
				g.app, g.repository, 7); got != 0 {
				t.Errorf("stale review observation events = %d, want none", got)
			}
		})
	}
}

func TestGitHubPRStateRetentionKeepsCurrentAndMailboxCopies(t *testing.T) {
	g := newGitHubFixture(t)
	source := g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{Event: githubmodel.EventPullRequestReview})
	sub := g.follow(t, source, "retained-review")
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	})
	g.pollReviews(t, sub.Subject, []githubmodel.ReviewObservation{testPRReview(7004, githubmodel.ReviewCommented, commitB)})
	g.reconcileSubscription(t, sub)
	before := prStateObservationEntries(t, g.entries(t, sub.SessionID))
	if len(before) != 1 {
		t.Fatalf("pre-retention mailbox observations = %d, want one", len(before))
	}
	sequence := before[0].Event.(githubmodel.ObservationEvent).Sequence
	if err := g.coordinator.Cleanup(t.Context(), now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_pr_state_event
		WHERE app_id = $1 AND repository_id = $2 AND pull_request_number = $3 AND sequence = $4`,
		g.app, g.repository, 7, sequence); got != 0 {
		t.Errorf("expired PR state log rows = %d, want zero", got)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_pr_state_current
		WHERE app_id = $1 AND repository_id = $2 AND pull_request_number = $3 AND event = 'pull_request_review'`,
		g.app, g.repository, 7); got != 1 {
		t.Errorf("retained review current rows = %d, want one", got)
	}
	if got := len(prStateObservationEntries(t, g.entries(t, sub.SessionID))); got != 1 {
		t.Errorf("retained mailbox observation copies = %d, want one", got)
	}

	late := g.followIn(t, "after-review-retention", source, "late-after-retention")
	g.reconcileSubscription(t, late)
	lateEntries := prStateObservationEntries(t, g.entries(t, late.SessionID))
	if len(lateEntries) != 1 || lateEntries[0].Event.(githubmodel.ObservationEvent).Sequence != sequence {
		t.Errorf("late post-retention snapshots = %+v, want current identity sequence %d", lateEntries, sequence)
	}
}

func TestPRWebhookCoverageMatchesTheStoredTransition(t *testing.T) {
	for _, async := range []bool{false, true} {
		t.Run(fmt.Sprintf("async=%t", async), func(t *testing.T) {
			g := newGitHubFixture(t)
			approved := testPRReview(101, githubmodel.ReviewApproved, commitA)
			dismissed := testPRReview(101, githubmodel.ReviewDismissed, commitA)
			for _, test := range []struct {
				name     string
				delivery githubstate.Ingest
				covered  bool
			}{
				{"opened", lifecycleDelivery(g, 7, githubmodel.PullRequestOpen, commitA, "main", "opened"), true},
				{"duplicate open", lifecycleDelivery(g, 7, githubmodel.PullRequestOpen, commitA, "main", "opened"), true},
				{"different action", lifecycleDelivery(g, 7, githubmodel.PullRequestOpen, commitA, "main", "reopened"), false},
				{"base edit", lifecycleDelivery(g, 7, githubmodel.PullRequestOpen, commitA, "next", "edited"), true},
				{"same-state edit", lifecycleDelivery(g, 7, githubmodel.PullRequestOpen, commitA, "next", "edited"), false},
				{"approval", reviewDelivery(g, 7, approved, "submitted"), true},
				{"duplicate approval", reviewDelivery(g, 7, approved, "submitted"), true},
				{"review edit", reviewDelivery(g, 7, approved, "edited"), false},
				{"dismissal", reviewDelivery(g, 7, dismissed, "dismissed"), true},
				{"late approval", reviewDelivery(g, 7, approved, "submitted"), false},
			} {
				d := test.delivery
				if created, err := g.coordinator.Receive(t.Context(), d, async); err != nil || !created {
					t.Fatalf("%s receipt = %t, %v", test.name, created, err)
				}
				if async {
					if applied, err := g.coordinator.applyNext(t.Context()); err != nil || !applied {
						t.Fatalf("%s applied = %t, %v", test.name, applied, err)
					}
				}
				var covered bool
				var action string
				if err := g.db.QueryRowContext(t.Context(), `SELECT pr_normalized, coalesce(pr_normalized_action, '')
					FROM github_delivery WHERE app_id = $1 AND delivery_id = $2`, g.app, d.DeliveryID).Scan(&covered, &action); err != nil {
					t.Fatal(err)
				}
				wantAction := ""
				if test.covered {
					wantAction = *d.Action
				}
				if covered != test.covered || action != wantAction {
					t.Errorf("%s coverage = %t %q, want %t %q", test.name, covered, action, test.covered, wantAction)
				}
			}
			if got := postgres.Count(t, g.db, "SELECT count(*) FROM github_pr_state_event WHERE app_id = $1", g.app); got != 4 {
				t.Errorf("transitions = %d, want open, base edit, approval and dismissal", got)
			}
		})
	}
}

func TestPollSupersedesQueuedPRStateWithoutDroppingRawActions(t *testing.T) {
	g := routedFixture(t, "targeted")
	ctx := t.Context()
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "pr")
	open := githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	}
	g.observePullRequest(t, sub, open)
	approval := testPRReview(11, githubmodel.ReviewApproved, commitA)
	for _, d := range []githubstate.Ingest{
		lifecycleDelivery(g, 7, githubmodel.PullRequestClosed, commitA, "main", "closed"),
		reviewDelivery(g, 7, approval, "submitted"),
	} {
		if ok, err := g.coordinator.Receive(ctx, d, true); err != nil || !ok {
			t.Fatalf("receive = %v, %v", ok, err)
		}
	}
	// Even a poll that confirms unchanged state supersedes a queued close.
	g.observePullRequest(t, sub, open)
	g.pollReviews(t, sub.Subject, []githubmodel.ReviewObservation{testPRReview(11, githubmodel.ReviewChangesRequested, commitA)})
	for range 2 {
		if ok, err := g.coordinator.applyNext(ctx); err != nil || !ok {
			t.Fatalf("apply = %v, %v", ok, err)
		}
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_pr_state_current WHERE app_id=$1
		AND (pr_state='OPEN' OR review_state='CHANGES_REQUESTED')`, g.app); got != 2 {
		t.Errorf("current rows = %d, want polled PR and review", got)
	}
	if got := postgres.Count(t, g.db, "SELECT count(*) FROM github_delivery WHERE app_id=$1 AND NOT pr_normalized", g.app); got != 2 {
		t.Errorf("raw actions = %d, want both unrepresented actions", got)
	}
}
