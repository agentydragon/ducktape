package client

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.

	"github.com/google/go-github/v93/github"
)

func splitRepository(repository string) (owner, name string, err error) {
	if !githubmodel.IsRepositoryName(repository) {
		return "", "", errors.New("repository must be owner/name")
	}
	owner, name, _ = strings.Cut(repository, "/")
	return owner, name, nil
}

func repositoryFrom(repository *github.Repository) (observation.Repository, error) {
	if repository.GetID() <= 0 || !githubmodel.IsRepositoryName(repository.GetFullName()) {
		return observation.Repository{}, &InvalidResponseError{Reason: "repository identity is missing or malformed"}
	}
	return observation.Repository{ID: repository.GetID(), Name: repository.GetFullName()}, nil
}

// Installation returns the ID of the App's installation for a repository. It is a NotInstalledError if the App has
// none that can see it, and a SuspendedError if the installation is suspended.
func (c *Client) Installation(ctx context.Context, repository string) (int64, error) {
	owner, name, err := splitRepository(repository)
	if err != nil {
		return 0, err
	}
	installation, err := callAsApp(ctx, c, true, func(ctx context.Context, client *github.Client) (*github.Installation, *github.Response, error) {
		return client.Apps.GetRepositoryInstallation(ctx, owner, name)
	})
	switch {
	case errors.Is(err, errMissing):
		return 0, &NotInstalledError{AccessError: AccessError{StatusCode: http.StatusNotFound}}
	case err != nil:
		return 0, err
	case installation.GetID() <= 0:
		return 0, &InvalidResponseError{Reason: "installation id is missing"}
	case installation.SuspendedAt != nil:
		return 0, &SuspendedError{AccessError: AccessError{StatusCode: http.StatusOK}}
	}
	return installation.GetID(), nil
}

// Repository reads a repository by name as an installation.
func (c *Client) Repository(ctx context.Context, name string, installationID int64) (observation.Repository, error) {
	owner, repo, err := splitRepository(name)
	if err != nil {
		return observation.Repository{}, err
	}
	repository, err := callAsInstallation(ctx, c, installationID, false, func(ctx context.Context, client *github.Client) (*github.Repository, *github.Response, error) {
		return client.Repositories.Get(ctx, owner, repo)
	})
	if err != nil {
		return observation.Repository{}, err
	}
	return repositoryFrom(repository)
}

// RepositoryByID reads a repository by its numeric ID as an installation.
func (c *Client) RepositoryByID(ctx context.Context, id, installationID int64) (observation.Repository, error) {
	repository, err := callAsInstallation(ctx, c, installationID, false, func(ctx context.Context, client *github.Client) (*github.Repository, *github.Response, error) {
		return client.Repositories.GetByID(ctx, id)
	})
	if err != nil {
		return observation.Repository{}, err
	}
	return repositoryFrom(repository)
}
