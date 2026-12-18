package rpc

import (
	"errors"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
)

var errGitHubDisabled = errors.New("GitHub provider is disabled")

// Only a permanent access failure rejects a pending watch. Other failures retry.
func accessDenied(err error) bool {
	var (
		provider     *sources.ProviderError
		notInstalled *client.NotInstalledError
		suspended    *client.SuspendedError
		access       *client.AccessError
		changed      *client.SourceChangedError
	)
	return errors.Is(err, errGitHubDisabled) || errors.As(err, &notInstalled) ||
		errors.As(err, &suspended) || errors.As(err, &access) || errors.As(err, &changed) ||
		(errors.As(err, &provider) && provider.Kind == model.FailureAccessDenied)
}
