package rpc

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
)

func (s *Notifications) authorizeWatch(ctx context.Context, watch sourceadapter.Source) (sourceadapter.Authorization, error) {
	source, ok := watch.(sourceadapter.GitHubSource)
	if !ok {
		return nil, errors.New("expected a GitHub source")
	}
	if s.github == nil {
		return nil, errGitHubDisabled
	}
	authorized, err := s.github.Authorize(ctx, source.Source)
	if err != nil {
		return nil, err
	}
	return sourceadapter.GitHubAuthorization{Access: authorized}, nil
}
