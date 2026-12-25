package client

import (
	"testing"

	fixture "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/testing" // Shared fake API server; avoids colliding with Go testing.
	"github.com/agentydragon/ducktape/agentplane/github_observer/observerconfig"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
)

func testRevision(sha string) githubmodel.HeadRevision {
	return githubmodel.HeadRevision{Repository: githubmodel.Repository{ID: 100, Name: "owner/repo"}, SHA: sha}
}

// newTestClient serves fake over HTTP and returns a client for it; edit adjusts the settings first.
func newTestClient(t *testing.T, fake *fixture.FakeGitHub, edit ...func(*observerconfig.GitHubApp)) *Client {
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
