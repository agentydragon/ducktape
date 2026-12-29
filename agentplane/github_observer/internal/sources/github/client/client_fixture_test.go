package client

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	fixture "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/testing" // Shared fake API server; avoids colliding with Go testing.
	"github.com/agentydragon/ducktape/agentplane/github_observer/observerconfig"
)

func testRevision(sha string) observation.HeadRevision {
	return observation.HeadRevision{Repository: observation.Repository{ID: 100, Name: "owner/repo"}, SHA: sha}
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
