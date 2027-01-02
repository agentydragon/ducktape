package store

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
)

func storedPlacement(harness sessionpb.Harness, uid string) *sessionpb.SessionPlacement {
	if harness == sessionpb.Harness_HARNESS_CENTRAL_SAMPLER {
		return &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{
			CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironmentUid: new(uid)},
		}}
	}
	return sessionplacement.ForHarness(harness, uid)
}

func testPlacement(spec *sessionpb.SessionSpec, environmentUID string) placement.SessionPlacement {
	if placement.PlacementOf(spec) == "" {
		spec.Placement = sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, environmentUID)
	}
	return placement.PlacementOf(spec)
}

func createSession(s *Store, ctx context.Context, sessionID, environmentUID string, spec *sessionpb.SessionSpec, setupScript *string) (*Session, error) {
	return createSessionForCaller(s, ctx, sessionID, environmentUID, spec, setupScript, testExecutionIdentity(), testStoreCaller())
}

func testExecutionIdentity() *identitypb.Identity {
	return &identitypb.Identity{Name: "dispatcher-test-identity", Uid: "00000000-0000-4000-8000-00000000a000"}
}

// testStoreCaller is the privileged component caller store fixtures write as.
func testStoreCaller() ServiceCaller { return ServiceCaller{SPIFFEID: peertls.AppURI} }

func createSessionForCaller(s *Store, ctx context.Context, sessionID, environmentUID string, spec *sessionpb.SessionSpec, setupScript *string, executionIdentity *identitypb.Identity, caller Caller) (*Session, error) {
	return s.CreateSessionWithAdmissionCheck(ctx, sessionID, environmentUID, testPlacement(spec, environmentUID),
		spec, setupScript, nil, SessionExecution{Identity: executionIdentity}, caller, nil)
}
