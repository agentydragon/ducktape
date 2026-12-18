package rpc

import (
	"errors"
	"fmt"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
)

func TestOnlyAccessFailuresRejectPendingWatches(t *testing.T) {
	denied := &sources.ProviderError{Kind: model.FailureAccessDenied}
	if !accessDenied(fmt.Errorf("authorize: %w", denied)) || !accessDenied(errGitHubDisabled) {
		t.Fatal("permanent denial would retry forever")
	}
	if accessDenied(errors.New("GitHub unavailable")) {
		t.Fatal("transient outage would reject a watch")
	}
}
