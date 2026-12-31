package sessionclient

import (
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
)

func sessionClientTestRequest(id string) *dispatcherpb.CreateSessionRequest {
	target := "environment-uid"
	return &dispatcherpb.CreateSessionRequest{
		SessionId:   id,
		Spec:        &sessionpb.SessionSpec{Cwd: "/workspace", Model: "model", Placement: sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, target)},
		IdentityUid: new("00000000-0000-4000-8000-00000000a100"),
	}
}
