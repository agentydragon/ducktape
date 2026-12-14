package rpc

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sessionidentity"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// subscribe creates the owner's subscription once the Session and the source are known to be the owner's to
// follow. The source is authorized before anything is persisted, even when replay starts after the last event.
//
// An Identity owns only Sessions the Session authority recorded as executing as that exact Identity
// incarnation.
func (s *Notifications) subscribe(ctx context.Context, caller identityActor, body sourceadapter.Subscribe) (subscriptionstore.Subscription, error) {
	if err := body.Validate(); err != nil {
		return subscriptionstore.Subscription{}, err
	}
	session, err := s.sessions.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: body.SessionID})
	if status.Code(err) == codes.NotFound {
		return subscriptionstore.Subscription{}, errNoSession
	}
	if err != nil {
		return subscriptionstore.Subscription{}, unavailable("Session", err)
	}
	recorded, ok := sessionidentity.RecordedIdentity(session.GetSession(), body.SessionID)
	if !ok || recorded != caller.identity {
		return subscriptionstore.Subscription{}, subscriptionstore.ErrNotFound
	}
	owner := subscriptionstore.Owner{Identity: caller.identity}
	authorization, err := s.authorizeWatch(ctx, owner, body.Source)
	if err != nil {
		return subscriptionstore.Subscription{}, err
	}
	return s.store.Subscribe(ctx, owner, body, authorization)
}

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
