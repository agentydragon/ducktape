package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestCreateSessionRequiresCanonicalUUIDBeforeConnecting(t *testing.T) {
	for _, sessionID := range []string{"not-a-uuid", "ABCDEFAB-CDEF-4ABC-8DEF-ABCDEFABCDEF", "abcdefabcdef4abcdefabcdefabcdef"} {
		code, stdout, stderr := invoke(nil, "session-dispatcher", "create", sessionID, "--sandbox-uid", "uid", "--identity-uid", "identity-uid", "--spec", "{}")
		if code != invocation.ExitUsage || stdout != "" || !strings.Contains(stderr, "SESSION_ID must be a canonical UUID") {
			t.Errorf("session-dispatcher create %q: exit %d, stdout %q, stderr %q; want canonical UUID usage error", sessionID, code, stdout, stderr)
		}
	}
}

func TestCreateSessionRefusesExplicitEmptyPins(t *testing.T) {
	for _, flag := range []string{"--sandbox", "--sandbox-uid", "--identity-uid"} {
		code, stdout, stderr := invoke(nil, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
			"--spec", `{"placement":{"centralSamplerV1":{}}}`, flag, "")
		if code != invocation.ExitUsage || stdout != "" || !strings.Contains(stderr, flag+" must not be empty") {
			t.Errorf("create with empty %s: exit %d, stdout %q, stderr %q; want usage error", flag, code, stdout, stderr)
		}
	}
}

func TestSessionListOmitsAuthorizationMetadataWithoutBearerConfiguration(t *testing.T) {
	for _, asJSON := range []bool{true, false} {
		fixture := &sessionListFixture{}
		server := fixture.newServer()
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, fixture)
		address := grpcserver.Serve(t, server)
		env := map[string]string{
			"AGENTPLANE_SESSIONS_URL": "http://" + address,
		}
		args := []string{"session-dispatcher", "list", "--limit", "1", "--after", "previous-page"}
		if asJSON {
			args = append([]string{"--json"}, args...)
		}
		code, stdout, stderr := invoke(env, args...)
		if code != 0 {
			t.Fatalf("session-dispatcher list: exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		request := onlyRequest[*dispatcherpb.ListSessionsRequest](t, &fixture.unaryLog)
		if authorization := fixture.authorization(); len(authorization) != 0 {
			t.Fatalf("Authorization metadata = %v; want no bearer when Sessions credential is unset", authorization)
		}
		if request.GetLimit() != 1 || request.GetPageToken() != "previous-page" {
			t.Fatalf("list request: %v", request)
		}
		if asJSON {
			page := &dispatcherpb.ListSessionsResponse{}
			if err := protojson.Unmarshal([]byte(stdout), page); err != nil {
				t.Fatal(err)
			}
			if len(page.GetSessions()) != 1 || page.GetSessions()[0].GetStatus().GetMaterialization() != dispatcherpb.SessionStatus_MATERIALIZATION_WAITING || page.GetNextPageToken() != "next-page" || stderr != "" {
				t.Fatalf("list JSON page: %v, stderr %q", page, stderr)
			}
		} else if !strings.Contains(stdout, "58cae82c-453d-4de7-ae5b-17a8f7596077") || !strings.Contains(stdout, "waiting") || !strings.Contains(stderr, "--after next-page") {
			t.Fatalf("list text: stdout %q, stderr %q", stdout, stderr)
		}
	}
}

type sessionListFixture struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
	unaryLog
}

func (f *sessionListFixture) ListSessions(_ context.Context, _ *dispatcherpb.ListSessionsRequest) (*dispatcherpb.ListSessionsResponse, error) {
	return &dispatcherpb.ListSessionsResponse{
		Sessions: []*dispatcherpb.Session{{
			SessionId: "58cae82c-453d-4de7-ae5b-17a8f7596077", Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{EnvironmentUid: "queued-sandbox-uid"}}},
			Status: &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_MATERIALIZATION_WAITING},
		}},
		NextPageToken: "next-page",
	}, nil
}

type createSessionFixture struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
	unaryLog
	createErr error
}

func (f *createSessionFixture) CreateSession(_ context.Context, request *dispatcherpb.CreateSessionRequest) (*dispatcherpb.CreateSessionResponse, error) {
	if f.createErr != nil {
		return nil, f.createErr
	}
	return &dispatcherpb.CreateSessionResponse{Session: &dispatcherpb.Session{
		SessionId: request.GetSessionId(), Placement: request.GetSpec().GetPlacement(),
		Status:   &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_MATERIALIZATION_WAITING},
		Identity: request.GetIdentity(),
	}}, nil
}

func sessionCreateEndpoint(t *testing.T, fixture *createSessionFixture) string {
	t.Helper()
	server := fixture.newServer()
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, fixture)
	return "http://" + grpcserver.Serve(t, server)
}

func TestCreateSessionByUIDNeedsOnlyDispatcher(t *testing.T) {
	fixture := &createSessionFixture{}
	env := map[string]string{"AGENTPLANE_SESSIONS_URL": sessionCreateEndpoint(t, fixture)}
	code, stdout, stderr := invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--sandbox-uid", "box-uid", "--identity-uid", "actor-uid", "--spec", `{"placement":{"environmentHosted":{"harness":"HARNESS_CODEX"}}}`)
	if code != 0 || !strings.Contains(stdout, "box-uid") {
		t.Fatalf("create: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	request := onlyRequest[*dispatcherpb.CreateSessionRequest](t, &fixture.unaryLog)
	if got := request.GetIdentity(); got.GetName() != "" || got.GetUid() != "actor-uid" {
		t.Fatalf("CreateSession identity = %v; want only actor-uid", got)
	}
	if got := request.GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironmentUid(); got != "box-uid" {
		t.Fatalf("CreateSession placement = %v; want only box-uid", got)
	}
}

func TestCreateSessionRejectsAmbiguousSelectorsBeforeWriting(t *testing.T) {
	sessions := &createSessionFixture{}
	environments := &environmentFixture{}
	env := environmentVars(environmentEndpoint(t, environments))
	env["AGENTPLANE_SESSIONS_URL"] = sessionCreateEndpoint(t, sessions)
	const spec = `{"placement":{"centralSamplerV1":{"executorEnvironmentUid":"original"}}}`
	for _, flags := range [][]string{
		{"--identity", "actor", "--spec", spec},
		{"--sandbox", "box", "--sandbox-uid", "original", "--spec", `{"placement":{"centralSamplerV1":{}}}`},
		{"--sandbox", "box", "--spec", spec},
		{"--sandbox-uid", "replacement", "--spec", spec},
		{"--sandbox", "box", "--spec", `{"placement":{"environmentHosted":{"environment":{"name":"other"}}}}`},
	} {
		args := []string{"session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077", "--identity-uid", "actor-uid"}
		code, out, stderr := invoke(env, append(args, flags...)...)
		if code != invocation.ExitUsage || out != "" {
			t.Errorf("create %q: exit %d, stdout %q, stderr %q", flags, code, out, stderr)
		}
	}
	if len(received[*dispatcherpb.CreateSessionRequest](&sessions.unaryLog)) != 0 || len(received[*environmentpb.GetEnvironmentByNameRequest](&environments.unaryLog)) != 0 {
		t.Fatal("ambiguous selectors reached the backend")
	}
}

func TestCreateSessionRejectsDiscoveredIdentityMismatch(t *testing.T) {
	env := environmentVars(environmentEndpoint(t, &environmentFixture{actingIdentity: &identitypb.Identity{Uid: "other"}}))
	sessions := &createSessionFixture{}
	env["AGENTPLANE_SESSIONS_URL"] = sessionCreateEndpoint(t, sessions)
	code, out, stderr := invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--sandbox", "sandbox-one", "--identity-uid", "actor-uid", "--spec", `{"placement":{"centralSamplerV1":{}}}`)
	if code != invocation.ExitRefused || out != "" || !strings.Contains(stderr, "other") || len(received[*dispatcherpb.CreateSessionRequest](&sessions.unaryLog)) != 0 {
		t.Fatalf("mismatched Identity: exit %d, stdout %q, stderr %q", code, out, stderr)
	}
}

func TestCreateSessionFromEnvironmentNamePinsEnvironmentUIDAndIdentity(t *testing.T) {
	environments := &environmentFixture{actingIdentity: &identitypb.Identity{Name: "workspace-agent", Uid: "acting-uid"}}
	sessions := &createSessionFixture{}
	env := environmentVars(environmentEndpoint(t, environments))
	env["AGENTPLANE_SESSIONS_URL"] = sessionCreateEndpoint(t, sessions)
	code, stdout, stderr := invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--sandbox", "sandbox-one", "--identity-uid", "acting-uid", "--spec", `{"placement":{"environmentHosted":{"harness":"HARNESS_CODEX"}}}`)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "sandbox-uid-1") || !strings.Contains(stdout, "acting-uid") {
		t.Fatalf("create by name: exit %d, stdout %q, stderr %q; want both resolved UIDs", code, stdout, stderr)
	}
	if lookup := onlyRequest[*environmentpb.GetEnvironmentByNameRequest](t, &environments.unaryLog); lookup.GetName() != "sandbox-one" {
		t.Fatalf("lookup = %v; want sandbox-one", lookup)
	}
	request := onlyRequest[*dispatcherpb.CreateSessionRequest](t, &sessions.unaryLog)
	if target := request.GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironmentUid(); target != "sandbox-uid-1" {
		t.Fatalf("Session placement target = %v; want the resolved Sandbox", target)
	}
	if identity := request.GetIdentity(); identity.GetName() != "" || identity.GetUid() != "acting-uid" {
		t.Fatalf("Session acting Identity = %v; want the bound Identity", identity)
	}
}

func TestCreateSessionNeverFollowsNameForAPinnedPlacement(t *testing.T) {
	sessions := &createSessionFixture{createErr: status.Error(codes.NotFound, "environment not found")}
	env := map[string]string{"AGENTPLANE_SESSIONS_URL": sessionCreateEndpoint(t, sessions)}
	code, stdout, stderr := invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--sandbox", "different", "--identity-uid", "acting-uid", "--spec", `{"placement":{"centralSamplerV1":{"executorEnvironmentUid":"old-uid"}}}`)
	if code != invocation.ExitUsage || !strings.Contains(stderr, "omit --sandbox") {
		t.Fatalf("mixed selectors: %d %s %s", code, stdout, stderr)
	}
	code, stdout, stderr = invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--identity-uid", "acting-uid", "--spec", `{"placement":{"centralSamplerV1":{"executorEnvironmentUid":"old-uid"}}}`)
	if code != invocation.ExitNotFound || stdout != "" {
		t.Fatalf("create with stale placement: exit %d, stdout %q, stderr %q; want NotFound", code, stdout, stderr)
	}
	target := onlyRequest[*dispatcherpb.CreateSessionRequest](t, &sessions.unaryLog).GetSpec().GetPlacement().GetCentralSamplerV1().GetExecutorEnvironmentUid()
	if target != "old-uid" {
		t.Fatalf("pinned placement = %v; want old-uid", target)
	}
}

func TestCreateSessionRefusesAnUnpinnedActingIdentity(t *testing.T) {
	environments := &environmentFixture{actingIdentity: &identitypb.Identity{Name: "workspace-agent"}}
	sessions := &createSessionFixture{}
	env := environmentVars(environmentEndpoint(t, environments))
	env["AGENTPLANE_SESSIONS_URL"] = sessionCreateEndpoint(t, sessions)
	code, stdout, stderr := invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--sandbox", "sandbox-one", "--spec", `{"placement":{"centralSamplerV1":{}}}`)
	if code != invocation.ExitUsage || stdout != "" || !strings.Contains(stderr, "identity-uid") {
		t.Fatalf("create without pin: exit %d, stdout %q, stderr %q; want refusal before write", code, stdout, stderr)
	}
	if len(received[*dispatcherpb.CreateSessionRequest](&sessions.unaryLog)) != 0 {
		t.Fatal("unpinned acting Identity triggered a Dispatcher write")
	}
}

func TestCreateSessionReportsOriginalPinsWhenDispatcherRefuses(t *testing.T) {
	environments := &environmentFixture{actingIdentity: &identitypb.Identity{Name: "workspace-agent", Uid: "original-identity"}}
	sessions := &createSessionFixture{createErr: status.Error(codes.FailedPrecondition, "sandbox identity changed")}
	env := environmentVars(environmentEndpoint(t, environments))
	env["AGENTPLANE_SESSIONS_URL"] = sessionCreateEndpoint(t, sessions)
	code, stdout, stderr := invoke(env, "--json", "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--sandbox", "sandbox-one", "--identity-uid", "original-identity", "--spec", `{"placement":{"centralSamplerV1":{}}}`)
	if code != invocation.ExitRefused || stdout != "" || !strings.Contains(stderr, "sandbox-uid-1") || !strings.Contains(stderr, "original-identity") {
		t.Fatalf("create after replacement: exit %d, stdout %q, stderr %q; want failure with original UIDs", code, stdout, stderr)
	}
	onlyRequest[*environmentpb.GetEnvironmentByNameRequest](t, &environments.unaryLog)
	request := onlyRequest[*dispatcherpb.CreateSessionRequest](t, &sessions.unaryLog)
	if target := request.GetSpec().GetPlacement().GetCentralSamplerV1().GetExecutorEnvironmentUid(); target != "sandbox-uid-1" {
		t.Fatalf("central Session target = %v; want the original UID", target)
	}
}
