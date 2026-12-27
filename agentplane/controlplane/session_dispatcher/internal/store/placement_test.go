package store

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
)

func testPlacement(spec *sessionpb.SessionSpec, environmentName, environmentUID string) placement.SessionPlacement {
	if placement.PlacementOf(spec) == "" {
		spec.Placement = sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, &sessionpb.ExactEnvironment{Name: environmentName, Uid: environmentUID})
	}
	return placement.PlacementOf(spec)
}

func createSession(s *Store, ctx context.Context, sessionID, environmentName, environmentUID string, spec *sessionpb.SessionSpec, setupScript *string) (*Session, error) {
	return createSessionForCaller(s, ctx, sessionID, environmentName, environmentUID, spec, setupScript, testExecutionIdentity(), testStoreCaller())
}

func testExecutionIdentity() *identitypb.Identity {
	return &identitypb.Identity{Name: "dispatcher-test-identity", Uid: "00000000-0000-4000-8000-00000000a000"}
}

// testStoreCaller is the privileged component caller store fixtures write as.
func testStoreCaller() ServiceCaller { return ServiceCaller{SPIFFEID: peertls.AppURI} }

func createSessionForCaller(s *Store, ctx context.Context, sessionID, environmentName, environmentUID string, spec *sessionpb.SessionSpec, setupScript *string, executionIdentity *identitypb.Identity, caller Caller) (*Session, error) {
	return s.CreateSessionWithAdmissionCheck(ctx, sessionID, environmentName, environmentUID, testPlacement(spec, environmentName, environmentUID),
		spec, setupScript, SessionExecution{Identity: executionIdentity}, caller, nil)
}
