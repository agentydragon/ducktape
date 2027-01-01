package rpc

import (
	"context"
	"testing"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

func serviceContext(t *testing.T, caller string) context.Context {
	t.Helper()
	return transporttesting.PeerContext(t, t.Context(), transporttesting.NewCA(t).Issue(t, caller))
}

func fixtureSettings() samplersettings.Settings {
	config := testsupport.Settings()
	config.ServiceCallerMethods = &samplerconfig.ServiceCallerMethods{
		Callers: map[string]*samplerconfig.ServiceCallerMethods_Grant{
			peertls.SessionsURI: {Methods: []string{
				harnesshostpb.HarnessHost_CreateSession_FullMethodName,
				harnesshostpb.HarnessHost_SubmitInput_FullMethodName,
				harnesshostpb.HarnessHost_ChangeModel_FullMethodName,
				harnesshostpb.HarnessHost_ChangeReasoningEffort_FullMethodName,
				harnesshostpb.HarnessHost_InterruptTurn_FullMethodName,
				harnesshostpb.HarnessHost_ListSessions_FullMethodName,
				harnesshostpb.HarnessHost_WatchSessions_FullMethodName,
			}},
		},
	}
	return samplersettings.Settings{Settings: config}
}
