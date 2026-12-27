package sessiondispatcher

import (
	"strings"
	"testing"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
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

func TestDispatchLineMapsUnknownStateToNamedUnknown(t *testing.T) {
	line, err := dispatchLine(&dispatcherpb.Dispatch{CommandId: "command", State: dispatcherpb.DeliveryState(99)})
	if err != nil || !strings.Contains(line, "unknown") || strings.Contains(line, "99") {
		t.Fatalf("dispatchLine() = %q, error %v; want the normalized unknown state", line, err)
	}
}

func TestCreatedSessionLineUsesReturnedLabelsWhenAvailable(t *testing.T) {
	target := &sessionpb.ExactEnvironment{Uid: "env-uid"}
	session := &dispatcherpb.Session{
		SessionId: "session",
		Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{
			CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironment: target},
		}},
		Identity: &identitypb.Identity{Uid: "actor-uid"},
		Status:   &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_MATERIALIZATION_WAITING},
	}
	if line, err := createdSessionLine(session); err != nil || line != "session  waiting  Kubernetes Sandbox UID env-uid  Identity UID actor-uid" {
		t.Fatalf("UID-only response: %q, %v", line, err)
	}
	target.Name, session.Identity.Name = "box", "actor"
	if line, err := createdSessionLine(session); err != nil || line != "session  waiting  box  Kubernetes Sandbox UID env-uid  Identity actor  Identity UID actor-uid" {
		t.Fatalf("named response: %q, %v", line, err)
	}
	session.Identity.Uid = ""
	if _, err := createdSessionLine(session); err == nil {
		t.Fatal("accepted an acting Identity without a UID")
	}
	target.Uid = ""
	if _, err := sessionLine(session); err == nil {
		t.Fatal("accepted an Environment without a UID")
	}
}
