package notifications

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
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
