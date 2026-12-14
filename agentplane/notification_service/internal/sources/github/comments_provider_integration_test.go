package github

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub observations from common notification types.
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

const (
	conversationPath = "/repos/owner/repo/issues/7/comments"
	inlinePath       = "/repos/owner/repo/pulls/7/comments"
)

func commentVersion(id int, body string, at time.Time) map[string]any {
	return map[string]any{"id": id, "body": body, "created_at": at, "updated_at": at}
}

func (h *harness) commentList(path string, comments ...map[string]any) {
	h.t.Helper()
	raw, err := json.Marshal(comments)
	if err != nil {
		h.t.Fatal(err)
	}
	h.fake.Respond(path, http.StatusOK, nil, string(raw))
}

func (h *harness) ageComments() {
	h.t.Helper()
	postgres.Exec(h.t, h.db, `UPDATE github_comment_refresh SET last_success_at = now() - interval '20 minutes';
        UPDATE subscription SET next_attempt = now()`)
}

func TestCommentRepairSharesReadsAndHonorsEachFollowersStart(t *testing.T) {
	h := newHarness(t)
	source := pullRequestSource(7, githubmodel.EventFilter{Event: githubmodel.EventIssueComment})
	first := h.follow(source, "first")
	second := h.follow(source, "second")
	// Both subscriptions predate a missed comment. A later follower joins
	// before either has polled, so a shared first-read baseline would lose it.
	postgres.Exec(t, h.db, `UPDATE subscription SET github_comments_since = now() - interval '1 hour'`)
	third := h.follow(source, "third")
	stamp := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	old := commentVersion(1, "before everyone", stamp.Add(-2*time.Hour))
	recent := commentVersion(2, "missed", stamp)
	h.commentList(conversationPath, old, recent)
	claim := h.claim()
	h.reconcileAll(claim)
	entries := h.entries(first.SessionID)
	if len(entries) != 1 {
		t.Fatalf("first poll = %+v, want just the new comment", entries)
	}
	requireEqual(t, entries[0].SubscriptionIDs, sortedIDs(first.ID, second.ID))
	if event, ok := entries[0].Event.(githubmodel.ObservationEvent); !ok || event.Event != githubmodel.EventIssueComment {
		t.Fatalf("repaired identity = %#v", entries[0].Event)
	}
	if h.fake.Count(conversationPath) != 1 || h.fake.Count(inlinePath) != 0 || h.fake.Count(reviewsPath) != 0 {
		t.Fatalf("want one shared conversation read only, got %v", h.fake.RequestURIs())
	}
	h.restart()
	h.ageComments()
	h.reconcileAll(claim)
	if len(h.mailbox.Requests()) != 2 {
		t.Fatalf("unchanged restart re-appended a comment: %+v", h.mailbox.Requests())
	}
	// A second edit in the same second must survive version deduplication.
	recent["body"] = "new text"
	old["updated_at"] = time.Now().UTC()
	old["body"] = "old thread, new edit"
	h.commentList(conversationPath, recent, old)
	h.ageComments()
	h.reconcileAll(claim)
	entries = h.entries(first.SessionID)
	if len(entries) != 3 {
		t.Fatalf("after edits = %+v, want both edits", entries)
	}
	requireEqual(t, entries[1].SubscriptionIDs, sortedIDs(first.ID, second.ID))
	requireEqual(t, entries[2].SubscriptionIDs, sortedIDs(first.ID, second.ID, third.ID))
}

func TestCommentWebhookAndPollKeepFirstIdentityAndRealActions(t *testing.T) {
	for _, webhookFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("webhookFirst=%t", webhookFirst), func(t *testing.T) {
			h := newHarness(t)
			all := h.follow(pullRequestSource(7, githubmodel.EventFilter{Event: githubmodel.EventIssueComment}), "all")
			created := h.follow(pullRequestSource(7, githubmodel.EventFilter{Event: githubmodel.EventIssueComment, Actions: []string{"created"}}), "created")
			c := commentVersion(44, "feedback", time.Now().UTC().Truncate(time.Microsecond))
			payload := comment(7)
			payload["comment"] = c
			h.commentList(conversationPath, c)
			if webhookFirst {
				h.ingest("issue_comment", payload)
			}
			claim := h.claim()
			h.reconcileAll(claim)
			if !webhookFirst {
				got := h.entries(all.SessionID)
				if len(got) != 1 || got[0].Event == nil {
					t.Fatalf("poll entries = %+v, want one observation", got)
				}
				requireEqual(t, got[0].SubscriptionIDs, sortedIDs(all.ID))
				h.ingest("issue_comment", payload)
				h.reconcileAll(claim)
			}
			entries := h.entries(all.SessionID)
			if webhookFirst {
				if len(entries) != 1 || entries[0].Event != nil {
					t.Fatalf("webhook-first entries = %+v, want raw only", entries)
				}
				requireEqual(t, entries[0].SubscriptionIDs, sortedIDs(all.ID, created.ID))
			} else {
				if len(entries) != 2 || entries[1].Event != nil {
					t.Fatalf("poll-first entries = %+v, want observation and explicitly selected webhook", entries)
				}
				requireEqual(t, entries[1].SubscriptionIDs, sortedIDs(created.ID))
			}
			payload["action"] = "deleted"
			h.ingest("issue_comment", payload)
			h.reconcileAll(claim)
			if got := h.entries(all.SessionID); len(got) != len(entries)+1 || got[len(entries)].Event != nil {
				t.Fatalf("deletion of observed version was suppressed: %+v", got)
			}
		})
	}
}

func TestCommentRepairFailureIsIndependentAndRetriesWithoutSkippingFeedback(t *testing.T) {
	h := newHarness(t)
	sub := h.follow(pullRequestSource(7), "follow")
	h.fake.Respond(conversationPath, http.StatusForbidden, nil, `{"message":"Resource not accessible by integration"}`)
	stamp := time.Now().UTC()
	h.commentList(inlinePath, commentVersion(1, "inline", stamp))
	h.ingest("issue_comment", comment(7))
	claim := h.claim()
	h.reconcileAll(claim)
	view := h.subscription(sub.ID)
	status := view.SourceStatus.(sourceadapter.GitHubStatus).Status
	if view.Failure != nil || status.IssueComments == nil || status.IssueComments.Failure == nil ||
		status.IssueComments.Failure.Kind != model.FailureAccessDenied || status.IssueComments.RetryAt == nil ||
		status.IssueComments.LastSuccessAt != nil || status.ReviewComments == nil || status.ReviewComments.LastSuccessAt == nil {
		t.Fatalf("comment failure did not stay on one resource: %+v", status)
	}
	if got := h.entries(sub.SessionID); len(got) != 2 {
		t.Fatalf("want raw comment and recovered inline comment despite failure, got %+v", got)
	}
	h.commentList(conversationPath, commentVersion(1, "conversation", stamp))
	postgres.Exec(t, h.db, `UPDATE github_comment_refresh SET next_attempt = now() WHERE event = 'issue_comment';
        UPDATE subscription SET next_attempt = now()`)
	h.restart()
	h.reconcileAll(claim)
	if got := h.entries(sub.SessionID); len(got) != 3 || h.fake.Count(inlinePath) != 1 {
		t.Fatalf("retry missed the conversation or read the inline list again: %+v, %v", got, h.fake.RequestURIs())
	}
}

func TestCommentActionOnlyAndIssueSubscriptionsDoNotPollPRComments(t *testing.T) {
	h := newHarness(t)
	h.follow(pullRequestSource(7, githubmodel.EventFilter{Event: githubmodel.EventPullRequestReviewComment, Actions: []string{"deleted"}}), "deleted")
	h.follow(githubmodel.Source{Repository: baseRepositoryName, Subject: githubmodel.IssueSubject{Number: 8}}, "issue")
	h.reconcileAll(h.claim())
	if h.fake.Count(inlinePath)+h.fake.Count(conversationPath)+h.fake.Count("/repos/owner/repo/issues/8/comments") != 0 {
		t.Fatalf("unselected comment reads: %v", h.fake.RequestURIs())
	}
}

func TestCommentObservationPagesAndOpaquePayloadRetention(t *testing.T) {
	h := newHarness(t)
	sub := h.follow(pullRequestSource(7, githubmodel.EventFilter{Event: githubmodel.EventIssueComment}), "follow")
	stamp := time.Now().UTC()
	var page []map[string]any
	for i := 1; i <= githubmodel.DeliveryPageSize+1; i++ {
		page = append(page, commentVersion(i, "body\x00text", stamp))
	}
	h.commentList(conversationPath, page...)
	h.reconcileAll(h.claim())
	entries := h.entries(sub.SessionID)
	if len(entries) != len(page) {
		t.Fatalf("entries = %d, want %d across pages", len(entries), len(page))
	}
	var got githubmodel.CommentObservation
	if err := json.Unmarshal(entries[0].Payload, &got); err != nil || got.Body != "body\x00text" {
		t.Fatalf("opaque body = %q, error = %v", got.Body, err)
	}
	cutoff := time.Now().Add(time.Hour)
	if err := h.provider.fanout.Cleanup(t.Context(), cutoff); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"github_comment_event", "github_subscription_observation"} {
		if count := postgres.Count(t, h.db, "SELECT count(*) FROM "+table); count != 0 {
			t.Fatalf("retained %d rows in %s after expiry", count, table)
		}
	}
}

func TestLateCommentReceiptStillReachesANewerFollower(t *testing.T) {
	h := newHarness(t)
	source := pullRequestSource(7, githubmodel.EventFilter{Event: githubmodel.EventIssueComment})
	first := h.follow(source, "before")
	c := commentVersion(51, "feedback", time.Now().UTC())
	h.commentList(conversationPath, c)
	claim := h.claim()
	h.reconcileAll(claim)
	later := h.follow(source, "after")
	payload := comment(7)
	payload["comment"] = c
	h.ingest("issue_comment", payload)
	h.reconcileAll(claim)
	entries := h.entries(first.SessionID)
	if len(entries) != 2 || entries[0].Event == nil || entries[1].Event != nil {
		t.Fatalf("want a recovered observation followed by one raw receipt, got %+v", entries)
	}
	requireEqual(t, entries[0].SubscriptionIDs, sortedIDs(first.ID))
	requireEqual(t, entries[1].SubscriptionIDs, sortedIDs(later.ID))
}
