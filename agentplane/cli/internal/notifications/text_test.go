package notifications

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestMergeabilityEventFilterHasNoActions(t *testing.T) {
	filters, err := parseEvents([]string{"mergeability_changed"})
	if err != nil || len(filters) != 1 || filters[0].GetEvent() != notificationspb.GitHubEventName_GITHUB_EVENT_NAME_MERGEABILITY_CHANGED || len(filters[0].GetActions()) != 0 {
		t.Fatalf("filters = %v, error = %v", filters, err)
	}
	if _, err := parseEvents([]string{"mergeability_changed:completed"}); err == nil {
		t.Fatal("mergeability_changed accepted an action suffix")
	}
}

func TestSubscriptionSummaryNamesEachFailedGitHubRefresh(t *testing.T) {
	raw := []byte(`{
		"id":"subscription",
		"source":{"github":{"repository":"owner/repo","subject":{"pullRequest":{"number":7}}}},
		"version":"1",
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
		"conversation comments: access_denied: comments denied",
		"inline comments: unavailable: inline unavailable",
		"checks: rate_limited: check runs rate limited; retry 2026-10-27T10:02:00Z",
		"statuses: access_denied: statuses denied; retry 2026-10-27T11:02:00Z",
		"reviews: unavailable: reviews unavailable; retry 2026-10-27T12:02:00Z",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("subscription line %q lacks %q", line, want)
		}
	}
}
