package rpc

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
)

func (s *Notifications) authorizeWatch(ctx context.Context, owner subscriptionstore.Owner, watch sourceadapter.Source) (sourceadapter.Authorization, error) {
	var authorization sourceadapter.Authorization
	switch source := watch.(type) {
	case sourceadapter.ActionsSource:
		authorization = sourceadapter.ActionsAuthorization{}
		if _, err := s.actions.Events(ctx, owner, source.RequestID, source.AfterSequence); err != nil {
			return nil, err
		}
	case sourceadapter.GitHubSource:
		if s.github == nil {
			return nil, errGitHubDisabled
		}
		authorized, err := s.github.Authorize(ctx, source.Source)
		if err != nil {
			return nil, err
		}
		authorization = sourceadapter.GitHubAuthorization{Access: authorized}
	default:
		return nil, errors.New("a validated source is an Action request or a GitHub subject")
	}
	return authorization, nil
}
