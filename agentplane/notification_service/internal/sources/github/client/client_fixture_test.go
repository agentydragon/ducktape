package client

import (
	"testing"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model"
	fixture "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/testing" // Shared fake API server; avoids colliding with Go testing.
	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
)

func testRevision(sha string) githubmodel.HeadRevision {
	return githubmodel.HeadRevision{Repository: githubmodel.Repository{ID: 100, Name: "owner/repo"}, SHA: sha}
}

// newTestClient serves fake over HTTP and returns a client for it; edit adjusts the settings first.
func newTestClient(t *testing.T, fake *fixture.FakeGitHub, edit ...func(*notificationconfig.GitHubApp)) *Client {
	t.Helper()
	settings := fake.Serve()
	for _, apply := range edit {
		apply(settings)
	}
	apiClient, err := New(settings, fixture.KeyPEM())
	if err != nil {
		t.Fatal(err)
	}
	return apiClient
}
