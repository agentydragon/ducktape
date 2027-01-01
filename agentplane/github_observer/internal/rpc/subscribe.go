package rpc

import (
	"context"

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
)

func (s *Provider) authorizeWatch(ctx context.Context, source githubmodel.Source) (githubstate.AccessKey, error) {
	if s.github == nil {
		return githubstate.AccessKey{}, errGitHubDisabled
	}
	return s.github.Authorize(ctx, source)
}
