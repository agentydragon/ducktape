package dispatcher

import (
	"errors"
	"testing"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestCreateSessionRefusesAnInvalidPlacementBeforeRecordingIt(t *testing.T) {
	ctx := admitted(t)
	service, queueStore, environment, runsAs := createSessionIdentityFixture(t)
	for name, spec := range map[string]*sessionpb.SessionSpec{
		"no placement":                          {},
		"Sampler with a fixed executor":         samplerSpec(new(environment.UID)),
		"Sampler with a present empty executor": samplerSpec(new("")),
		"native without an Environment": {Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{
			EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Harness: sessionpb.Harness_HARNESS_CODEX},
		}}},
	} {
		t.Run(name, func(t *testing.T) {
			request := &dispatcherpb.CreateSessionRequest{SessionId: uuid.NewString(), IdentityUid: new(runsAs.GetUid()), Spec: spec}
			if _, err := service.CreateSession(ctx, request); status.Code(err) != codes.InvalidArgument {
				t.Fatalf("CreateSession with placement %v = %v, want InvalidArgument", spec.GetPlacement(), err)
			}
			if _, err := queueStore.GetSession(ctx, request.GetSessionId()); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("refused CreateSession left a Session row: %v", err)
			}
		})
	}
}
