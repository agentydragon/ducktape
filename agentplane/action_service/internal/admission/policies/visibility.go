package policies

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
)

// Visibility is the anonymous evidence required by github_public_repository.
type Visibility interface {
	IsPublic(context.Context, string, string) (bool, error)
}

type ObserverVisibility struct {
	Client readspb.GitHubReadsServiceClient
}

func (o ObserverVisibility) IsPublic(ctx context.Context, owner, repo string) (bool, error) {
	if o.Client == nil {
		return false, errors.New("GitHub Observer not configured")
	}
	evidence, err := o.Client.GetRepositoryVisibility(ctx, &readspb.GetRepositoryVisibilityRequest{Repository: &readspb.Repository{Owner: owner, Name: repo}})
	return evidence.GetPublic(), err
}
