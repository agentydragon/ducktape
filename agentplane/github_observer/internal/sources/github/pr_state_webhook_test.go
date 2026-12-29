package github

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"                    // Distinguishes GitHub-owned types from common subscription model types.
	"github.com/google/uuid"
)

func TestWebhookPRStateNormalizesLowercaseReviewAndKeepsReviewCommit(t *testing.T) {
	fields := `"pull_request":{"number":7,"head":{"sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}},
"review":{"id":91,"user":{"id":42,"login":"reviewer"},"state":"approved","commit_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","submitted_at":"2026-10-27T10:11:12Z","body":"looks good","html_url":"https://github.test/reviews/91"}`
	delivery, err := parsePRWebhook(githubmodel.EventPullRequestReview, "submitted", fields)
	review, lifecycle := delivery.Review, delivery.Lifecycle
	if err != nil {
		t.Fatal(err)
	}
	if lifecycle != nil {
		t.Fatalf("lifecycle = %+v, want nil", lifecycle)
	}
	if review == nil {
		t.Fatal("review = nil, want a normalized review")
	}
	if review.PullRequestNumber != 7 || review.Review.ID != 91 || review.Review.State != observation.ReviewApproved ||
		review.Review.CommitSHA != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" ||
		review.Review.Action == nil || *review.Review.Action != "submitted" {
		t.Errorf("review = %+v, want submitted review 91 with its own commit SHA", review)
	}
}

func TestWebhookPRStateNormalizesDismissedReview(t *testing.T) {
	fields := `"pull_request":{"number":8,"head":{"sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}},
"review":{"id":92,"user":{"id":43,"login":"reviewer"},"state":"dismissed","commit_id":"cccccccccccccccccccccccccccccccccccccccc","body":"dismissed","html_url":"https://github.test/reviews/92"}`
	delivery, err := parsePRWebhook(githubmodel.EventPullRequestReview, "dismissed", fields)
	review, lifecycle := delivery.Review, delivery.Lifecycle
	if err != nil {
		t.Fatal(err)
	}
	if lifecycle != nil || review == nil || review.Review.State != observation.ReviewDismissed ||
		review.Review.Action == nil || *review.Review.Action != "dismissed" {
		t.Errorf("review = %+v, lifecycle = %+v; want a dismissed review", review, lifecycle)
	}
}

func TestWebhookPRStateSkipsPendingMinimalAndEditedReviewActivity(t *testing.T) {
	tests := []struct {
		name   string
		action string
		review string
	}{
		{name: "pending", action: "submitted", review: `{"id":1,"state":"pending"}`},
		{name: "id-only review", action: "submitted", review: `{"id":1}`},
		{name: "missing review", action: "submitted"},
		{name: "missing review id", action: "dismissed", review: `{"state":"dismissed"}`},
		{name: "edited stays raw", action: "edited", review: `{"id":1,"state":"approved"}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fields := `"pull_request":{"number":7,"head":{"sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}}`
			if test.review != "" {
				fields += `,"review":` + test.review
			}
			delivery, err := parsePRWebhook(githubmodel.EventPullRequestReview, test.action, fields)
			if err != nil || delivery.Review != nil || delivery.Lifecycle != nil || len(delivery.Subjects) != 1 {
				t.Errorf("ParseDelivery = %+v, %v, want PR activity without derived state", delivery, err)
			}
		})
	}
}

func TestWebhookPRStateMapsLifecycleUsingStateAndMerged(t *testing.T) {
	tests := []struct {
		name   string
		action string
		state  string
		merged bool
		want   observation.PullRequestState
	}{
		{name: "open", action: "opened", state: "open", want: observation.PullRequestOpen},
		{name: "reopened", action: "reopened", state: "open", want: observation.PullRequestOpen},
		{name: "synchronize", action: "synchronize", state: "open", want: observation.PullRequestOpen},
		{name: "edited", action: "edited", state: "open", want: observation.PullRequestOpen},
		{name: "closed", action: "closed", state: "closed", want: observation.PullRequestClosed},
		{name: "merged", action: "closed", state: "closed", merged: true, want: observation.PullRequestMerged},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fields := `"pull_request":{"number":9,"state":"` + test.state + `","merged":` + strconv.FormatBool(test.merged) + `,"head":{"sha":"dddddddddddddddddddddddddddddddddddddddd"},"base":{"ref":"main"}}`
			delivery, err := parsePRWebhook(githubmodel.EventPullRequest, test.action, fields)
			review, lifecycle := delivery.Review, delivery.Lifecycle
			if err != nil {
				t.Fatal(err)
			}
			if review != nil || lifecycle == nil || lifecycle.PullRequestNumber != 9 || lifecycle.State != test.want ||
				lifecycle.HeadSHA != "dddddddddddddddddddddddddddddddddddddddd" || lifecycle.BaseRef != "main" {
				t.Errorf("lifecycle = %+v, review = %+v; want lifecycle state %q", lifecycle, review, test.want)
			}
		})
	}
}

func TestWebhookPRStatePreservesIncompleteLifecycleAndRejectsMalformedCompleteFacts(t *testing.T) {
	const minimal = `"pull_request":{"number":10,"state":"open","head":{"sha":"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"},"base":{"ref":"main"}}`
	delivery, err := parsePRWebhook(githubmodel.EventPullRequest, "synchronize", minimal)
	if err != nil || delivery.Review != nil || delivery.Lifecycle != nil || len(delivery.Subjects) != 1 {
		t.Errorf("incomplete lifecycle = %+v, %v, want PR activity without derived state", delivery, err)
	}

	complete := strings.Replace(minimal, `"state"`, `"merged":false,"state"`, 1)
	for name, fields := range map[string]string{
		"bad merged type": strings.Replace(complete, "false", `"false"`, 1),
		"open and merged": strings.Replace(complete, "false", "true", 1),
		"bad head SHA":    strings.Replace(complete, strings.Repeat("e", 40), "not-a-sha", 1),
		"bad state":       strings.Replace(complete, "open", "unknown", 1),
		"empty base":      strings.Replace(complete, "main", "", 1),
		"long base":       strings.Replace(complete, "main", strings.Repeat("é", 256), 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parsePRWebhook(githubmodel.EventPullRequest, "synchronize", fields); !errors.Is(err, ErrInvalidPayload) {
				t.Fatalf("ParseDelivery error = %v, want invalid payload", err)
			}
		})
	}
}

func parsePRWebhook(event githubmodel.EventName, action, fields string) (githubstate.Ingest, error) {
	raw := `{"installation":{"id":11},"repository":{"id":100,"full_name":"owner/repo"},"action":` +
		strconv.Quote(action) + `,` + fields + `}`
	return ParseDelivery(11, string(event), uuid.New(), []byte(raw))
}
