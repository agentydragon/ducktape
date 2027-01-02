package notifications

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestMergeabilityEventFilterHasNoActions(t *testing.T) {
	filters, err := parseEvents([]string{"GITHUB_EVENT_NAME_MERGEABILITY_CHANGED"})
	if err != nil || len(filters) != 1 || filters[0].GetEvent() != notificationspb.GitHubEventName_GITHUB_EVENT_NAME_MERGEABILITY_CHANGED || len(filters[0].GetActions()) != 0 {
		t.Fatalf("filters = %v, error = %v", filters, err)
	}
	if _, err := parseEvents([]string{"GITHUB_EVENT_NAME_MERGEABILITY_CHANGED:completed"}); err == nil {
		t.Fatal("mergeability_changed accepted an action suffix")
	}
}

func TestGitHubEventFilterRequiresFullEnumName(t *testing.T) {
	for _, name := range []string{"issue_comment:created", "github_event_name_issue_comment", "GITHUB_EVENT_NAME_UNSPECIFIED", "GITHUB_EVENT_NAME_NOT_AN_EVENT"} {
		if _, err := parseEvents([]string{name}); err == nil {
			t.Errorf("accepted --event %q", name)
		}
	}
}

func TestSubscriptionSummaryNamesEachFailedGitHubRefresh(t *testing.T) {
	raw := []byte(`{
		"id":"subscription",
		"source":{"github":{"repository":"owner/repo","subject":{"pullRequest":{"number":7}}}},
		"version":"1",
		"errorKind":"SOURCE_FAILURE_KIND_PROCESSING_ERROR",
		"github":{
			"checkRuns":{"lastSuccessAt":"2026-10-27T10:00:00Z","errorKind":"SOURCE_FAILURE_KIND_RATE_LIMITED","error":"check runs rate limited","retryAt":"2026-10-27T10:02:00Z"},
			"commitStatuses":{"lastSuccessAt":"2026-10-27T11:00:00Z","errorKind":"SOURCE_FAILURE_KIND_ACCESS_DENIED","error":"statuses denied","retryAt":"2026-10-27T11:02:00Z"},
			"reviews":{"lastSuccessAt":"2026-10-27T12:00:00Z","errorKind":"SOURCE_FAILURE_KIND_UNAVAILABLE","error":"reviews unavailable","retryAt":"2026-10-27T12:02:00Z","refreshingUntil":"2026-10-27T12:03:00Z"},
			"issueComments":{"errorKind":"SOURCE_FAILURE_KIND_ACCESS_DENIED","error":"comments denied"},
			"reviewComments":{"errorKind":"SOURCE_FAILURE_KIND_UNAVAILABLE","error":"inline unavailable"}
		}
	}`)
	var subscription notificationspb.Subscription
	if err := protojson.Unmarshal(raw, &subscription); err != nil {
		t.Fatal(err)
	}
	line, err := subscriptionLine(&subscription)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"error SOURCE_FAILURE_KIND_PROCESSING_ERROR",
		"conversation comments: SOURCE_FAILURE_KIND_ACCESS_DENIED: comments denied",
		"inline comments: SOURCE_FAILURE_KIND_UNAVAILABLE: inline unavailable",
		"checks: SOURCE_FAILURE_KIND_RATE_LIMITED: check runs rate limited; retry 2026-10-27T10:02:00Z",
		"statuses: SOURCE_FAILURE_KIND_ACCESS_DENIED: statuses denied; retry 2026-10-27T11:02:00Z",
		"reviews: SOURCE_FAILURE_KIND_UNAVAILABLE: reviews unavailable; retry 2026-10-27T12:02:00Z",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("subscription line %q lacks %q", line, want)
		}
	}
}
