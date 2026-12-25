package sessionclient

import (
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
)

func sessionClientTestRequest(id string) *dispatcherpb.CreateSessionRequest {
	target := &sessionpb.ExactEnvironment{Name: "operator-sandbox", Uid: "sandbox-uid"}
	return &dispatcherpb.CreateSessionRequest{
		SessionId: id,
		Spec:      &sessionpb.SessionSpec{Cwd: "/workspace", Model: "model", Placement: sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, target)},
		Identity:  &identitypb.Identity{Name: "operator-identity", Uid: "identity-uid"},
	}
}
