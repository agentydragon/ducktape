package rpc

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
)

func serviceContext(t *testing.T, caller string) context.Context {
	t.Helper()
	return transporttesting.PeerContext(t, t.Context(), transporttesting.NewCA(t).Issue(t, caller))
}

func fixtureSettings() samplersettings.Settings {
	config := testsupport.Settings()
	config.ServiceCallers = []string{peertls.SessionsURI}
	return samplersettings.Settings{Settings: config}
}
