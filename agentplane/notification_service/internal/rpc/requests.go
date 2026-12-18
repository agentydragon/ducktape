package rpc

import (
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/sourcecodec"

	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/google/uuid"
)

func invalidRequest(format string, args ...any) error {
	return fmt.Errorf("%w: %s", model.ErrInvalid, fmt.Sprintf(format, args...))
}

func parseID(field, value string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil {
		return uuid.Nil, invalidRequest("%s must be a UUID", field)
	}
	return id, nil
}

func sourceBody(source *notificationspb.Source) (sourceadapter.Source, error) {
	switch provider := source.GetProvider().(type) {
	case *notificationspb.Source_Actions:
		requestID, err := parseID("source.actions.request_id", provider.Actions.GetRequestId())
		if err != nil {
			return nil, err
		}
		return sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: requestID, AfterSequence: provider.Actions.GetAfterSequence()}), nil
	case *notificationspb.Source_Github:
		github, err := sourcecodec.GitHub(provider.Github)
		if err != nil {
			return nil, err
		}
		return sourceadapter.WrapGitHubSource(github), nil
	default:
		return nil, invalidRequest("source must be an Action request or a GitHub subject")
	}
}

// errNoSession is a Session the Session Dispatcher does not hold, which is as unknown as a missing subscription.
var errNoSession = errors.New("the Session Dispatcher holds no such Session")
