package dispatcher

import (
	"context"
	"testing"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
)

func sessionSpecFor(harness sessionpb.Harness, environmentName, environmentUID string) *sessionpb.SessionSpec {
	target := &sessionpb.ExactEnvironment{Name: environmentName, Uid: environmentUID}
	return &sessionpb.SessionSpec{Placement: sessionplacement.ForHarness(harness, target)}
}

func nativeCreateRequest(sessionID, environmentName, environmentUID string, identity *identitypb.Identity) *dispatcherpb.CreateSessionRequest {
	return &dispatcherpb.CreateSessionRequest{
		SessionId: sessionID, Identity: identity,
		Spec: sessionSpecFor(sessionpb.Harness_HARNESS_CODEX, environmentName, environmentUID),
	}
}

func testPlacement(spec *sessionpb.SessionSpec, environmentName, environmentUID string) placement.SessionPlacement {
	if placement.PlacementOf(spec) == "" {
		spec.Placement = sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, &sessionpb.ExactEnvironment{Name: environmentName, Uid: environmentUID})
	}
	return placement.PlacementOf(spec)
}

func createSession(s *store.Store, ctx context.Context, sessionID, environmentName, environmentUID string, spec *sessionpb.SessionSpec, setupScript *string) (*store.Session, error) {
	return createSessionForCaller(s, ctx, sessionID, environmentName, environmentUID, spec, setupScript, testExecutionIdentity(), testStoreCaller())
}

func testExecutionIdentity() *identitypb.Identity {
	return &identitypb.Identity{Name: "dispatcher-test-identity", Uid: "00000000-0000-4000-8000-00000000a000"}
}

// testStoreCaller is the privileged component caller store fixtures write as.
func testStoreCaller() store.ServiceCaller { return store.ServiceCaller{SPIFFEID: peertls.AppURI} }

func createSessionForCaller(s *store.Store, ctx context.Context, sessionID, environmentName, environmentUID string, spec *sessionpb.SessionSpec, setupScript *string, executionIdentity *identitypb.Identity, caller store.Caller) (*store.Session, error) {
	return s.CreateSessionWithAdmissionCheck(ctx, sessionID, environmentName, environmentUID, testPlacement(spec, environmentName, environmentUID),
		spec, setupScript, store.SessionExecution{Identity: executionIdentity}, caller, nil)
}

func expireSessionLease(t *testing.T, queueStore *store.Store, owner store.SessionOwner) {
	t.Helper()
	if _, err := queueStore.DB.ExecContext(t.Context(), `UPDATE session_delivery_lease
		SET expires_at=clock_timestamp()-interval '1 second' WHERE session_id=$1 AND holder=$2`, owner.SessionID, owner.Holder); err != nil {
		t.Fatal(err)
	}
}
