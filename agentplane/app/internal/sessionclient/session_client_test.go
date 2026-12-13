package sessionclient

import (
	"context"
	"errors"
	"strings"
	"testing"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

type fakeSessionDispatcher struct {
	openRequest *dispatcherpb.CreateSessionRequest
	opening     *dispatcherpb.Session
}

func (f *fakeSessionDispatcher) CreateSession(_ context.Context, request *dispatcherpb.CreateSessionRequest) (*dispatcherpb.CreateSessionResponse, error) {
	// Retain the actual request so a copy here cannot mask aliases to caller-owned data.
	f.openRequest = request
	return &dispatcherpb.CreateSessionResponse{Session: f.opening}, nil
}

func sessionClientTestSpec() *sessionpb.SessionSpec {
	return &sessionpb.SessionSpec{Cwd: "/workspace", Model: "model", Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{
		Environment: &sessionpb.ExactEnvironment{Name: "operator-sandbox", Uid: "sandbox-uid"}, Harness: sessionpb.Harness_HARNESS_CODEX,
	}}}}
}

func sessionClientTestRequest(id string) *dispatcherpb.CreateSessionRequest {
	return &dispatcherpb.CreateSessionRequest{SessionId: id, Spec: sessionClientTestSpec(), Identity: sessionClientTestIdentity()}
}

func sessionClientTestIdentity() *identitypb.Identity {
	return &identitypb.Identity{Name: "operator-identity", Uid: "identity-uid"}
}

func TestParseSessionSpecOverlaysDefaultsAndRejectsUnknownFields(t *testing.T) {
	defaults := sessionClientTestSpec()
	parsed, err := ParseSessionSpec(defaults, map[string]any{"model": "", "instructions": "follow this"})
	if err != nil {
		t.Fatal(err)
	}
	if parsed.GetPlacement().GetEnvironmentHosted().GetHarness() != sessionpb.Harness_HARNESS_CODEX || parsed.GetCwd() != defaults.GetCwd() || parsed.GetModel() != "" || parsed.GetInstructions() != "follow this" {
		t.Fatalf("parsed spec = %v", parsed)
	}
	if _, err := ParseSessionSpec(defaults, map[string]any{"not_a_field": true}); err == nil {
		t.Fatal("unknown proto-JSON field was accepted")
	}
}

func TestCreateSessionPreservesIdentitySpecAndOptionalSetupScript(t *testing.T) {
	sessionID := uuid.MustParse("0a27b278-a057-48c5-8c46-10765b069e39")
	spec := sessionClientTestSpec()
	setup := ""
	dispatcher := &fakeSessionDispatcher{opening: &dispatcherpb.Session{
		SessionId: sessionID.String(), Placement: spec.GetPlacement(),
	}}
	client, err := New(dispatcher)
	if err != nil {
		t.Fatal(err)
	}
	identity := sessionClientTestIdentity()
	opening, err := client.CreateSession(context.Background(), "operator-sandbox", "sandbox-uid", identity, sessionID, spec, &setup)
	if err != nil {
		t.Fatal(err)
	}
	request := dispatcher.openRequest
	if opening != dispatcher.opening {
		t.Fatalf("unexpected opening: %v", opening)
	}
	setup = "changed after call"
	identity.Uid = "changed"
	spec.Model = "changed"
	want := sessionClientTestRequest(sessionID.String())
	want.SetupScript = proto.String("")
	if !proto.Equal(request, want) {
		t.Fatalf("CreateSession request = %v, want %v", request, want)
	}

	dispatcher.opening = nil
	if _, err := client.CreateSession(context.Background(), "operator-sandbox", "sandbox-uid", sessionClientTestIdentity(), sessionID, spec, nil); err == nil {
		t.Fatal("missing or mismatched opening identity was accepted")
	} else {
		var notFound *SessionNotFoundError
		if !errors.As(err, &notFound) {
			t.Fatalf("error = %T %v, want SessionNotFoundError", err, err)
		}
	}
	if dispatcher.openRequest.SetupScript != nil {
		t.Fatalf("absent setup script should stay absent: %v", dispatcher.openRequest)
	}
	longScript := strings.Repeat("界", MaxSetupScriptCharacters+1)
	if _, err := client.CreateSession(context.Background(), "operator-sandbox", "sandbox-uid", sessionClientTestIdentity(), sessionID, spec, &longScript); err == nil {
		t.Fatal("overlong setup script was accepted")
	}
}

func TestCreateSessionForwardsNilUUID(t *testing.T) {
	dispatcher := &fakeSessionDispatcher{opening: &dispatcherpb.Session{
		SessionId: uuid.Nil.String(), Placement: sessionClientTestSpec().GetPlacement(),
	}}
	client, err := New(dispatcher)
	if err != nil {
		t.Fatal(err)
	}
	opening, err := client.CreateSession(context.Background(), "operator-sandbox", "sandbox-uid", sessionClientTestIdentity(), uuid.Nil, sessionClientTestSpec(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if dispatcher.openRequest.GetSessionId() != uuid.Nil.String() || dispatcher.openRequest.GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironment().GetUid() != "sandbox-uid" ||
		opening.GetSessionId() != uuid.Nil.String() {
		t.Fatalf("nil UUID was not forwarded: request=%v opening=%v", dispatcher.openRequest, opening)
	}
}
