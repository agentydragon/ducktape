package rpc

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
)

func TestNotificationsIsStreamingOnly(t *testing.T) {
	if methods := notificationspb.Notifications_ServiceDesc.Methods; len(methods) != 0 {
		t.Fatalf("unexpected unary endpoints: %v", methods)
	}
}

func githubRequest(key string) *notificationspb.CreateSubscriptionRequest {
	request := createRequest(key)
	request.Source = &notificationspb.Source{Provider: &notificationspb.Source_Github{Github: &notificationspb.GitHubSource{
		Repository: "test-owner/test-repo",
		Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_PullRequest{
			PullRequest: &notificationspb.PullRequestSubject{Number: 7},
		}},
		Events: []*notificationspb.GitHubEventFilter{
			{Event: notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PULL_REQUEST, Actions: []string{"opened", "closed"}},
			{Event: notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CHECK_RUN},
		},
	}}}
	return request
}
