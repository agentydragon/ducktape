package rpc

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestGitHubRefreshStatusViewsSeparateCheckRunsCommitStatusesAndReviews(t *testing.T) {
	resources := []struct {
		name     string
		kind     model.SourceFailureKind
		wantKind notificationspb.SourceFailureKind
	}{
		{"check runs", model.FailureRateLimited, notificationspb.SourceFailureKind_SOURCE_FAILURE_KIND_RATE_LIMITED},
		{"commit statuses", model.FailureAccessDenied, notificationspb.SourceFailureKind_SOURCE_FAILURE_KIND_ACCESS_DENIED},
		{"reviews", model.FailureUnavailable, notificationspb.SourceFailureKind_SOURCE_FAILURE_KIND_UNAVAILABLE},
	}
	statuses := make([]*githubstate.RefreshStatus, len(resources))
	want := make([]*notificationspb.GitHubRefreshStatus, len(resources))
	for i, resource := range resources {
		// Each resource has times and a failure of its own, so a view built from another resource's status differs.
		lastSuccess := time.Date(2026, 10, 27, 10+i, 0, 0, 0, time.UTC)
		errorSince := lastSuccess.Add(time.Minute)
		errorObserved := errorSince.Add(time.Second)
		retryAt := errorObserved.Add(time.Minute)
		refreshingUntil := retryAt.Add(time.Minute)
		message := resource.name + " failed"
		statuses[i] = &githubstate.RefreshStatus{
			LastSuccessAt:   &lastSuccess,
			Failure:         &model.SourceFailure{Kind: resource.kind, Message: message, Since: errorSince, ObservedAt: errorObserved},
			RetryAt:         &retryAt,
			RefreshingUntil: &refreshingUntil,
		}
		want[i] = &notificationspb.GitHubRefreshStatus{
			LastSuccessAt: timestamppb.New(lastSuccess), ErrorKind: resource.wantKind.Enum(), Error: proto.String(message),
			ErrorSince: timestamppb.New(errorSince), ErrorObservedAt: timestamppb.New(errorObserved),
			RetryAt: timestamppb.New(retryAt), RefreshingUntil: timestamppb.New(refreshingUntil),
		}
	}
	status, err := githubStatusView(&githubstate.Status{
		Subject:   githubstate.SubjectStatus{Key: githubstate.SubjectKey{RepositoryID: 22, Kind: "pull_request", Key: "7"}},
		CheckRuns: statuses[0], CommitStatuses: statuses[1], Reviews: statuses[2],
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, got := range []*notificationspb.GitHubRefreshStatus{status.GetCheckRuns(), status.GetCommitStatuses(), status.GetReviews()} {
		if !proto.Equal(got, want[i]) {
			t.Errorf("%s refresh view = %v, want %v", resources[i].name, got, want[i])
		}
	}
}
