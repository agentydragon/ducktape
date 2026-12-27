package sessiondispatcher

import (
	"testing"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
)

func TestSessionLineRejectsIncompleteResource(t *testing.T) {
	for _, session := range []*dispatcherpb.Session{
		{SessionId: "session", Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: "sandbox", Uid: "uid"}}}}},
		{SessionId: "session", Status: &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_MATERIALIZATION_WAITING}},
	} {
		if _, err := sessionLine(session); err == nil {
			t.Errorf("sessionLine(%v) accepted an incomplete Session", session)
		}
	}
}
