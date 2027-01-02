package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestCreateSessionRequiresCanonicalUUIDBeforeConnecting(t *testing.T) {
	for _, sessionID := range []string{"not-a-uuid", "ABCDEFAB-CDEF-4ABC-8DEF-ABCDEFABCDEF", "abcdefabcdef4abcdefabcdefabcdef"} {
		code, stdout, stderr := invoke(nil, "session-dispatcher", "create", sessionID, "--environment-uid", "uid", "--identity-uid", "identity-uid", "--spec", "{}")
		if code != invocation.ExitUsage || stdout != "" || !strings.Contains(stderr, "SESSION_ID must be a canonical UUID") {
			t.Errorf("session-dispatcher create %q: exit %d, stdout %q, stderr %q; want canonical UUID usage error", sessionID, code, stdout, stderr)
		}
	}
}

func TestCreateSessionRefusesExplicitEmptyPins(t *testing.T) {
	for _, flag := range []string{"--environment", "--environment-uid", "--identity-uid"} {
		code, stdout, stderr := invoke(nil, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
			"--spec", `{"placement":{"centralSamplerV1":{}}}`, flag, "")
		if code != invocation.ExitUsage || stdout != "" || !strings.Contains(stderr, flag+" must not be empty") {
			t.Errorf("create with empty %s: exit %d, stdout %q, stderr %q; want usage error", flag, code, stdout, stderr)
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
			SessionId: "58cae82c-453d-4de7-ae5b-17a8f7596077",
			Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{}}},
			Status:    &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_MATERIALIZATION_WAITING},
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
		Identity: &identitypb.Identity{Uid: request.GetIdentityUid()},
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
	env := listService(map[string]string{}, "sessions", sessionCreateEndpoint(t, fixture))
	code, stdout, stderr := invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--environment-uid", "box-uid", "--identity-uid", "actor-uid", "--spec", `{"placement":{"environmentHosted":{"harness":"HARNESS_CODEX"}}}`)
	if code != 0 || !strings.Contains(stdout, "box-uid") {
		t.Fatalf("create: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	request := onlyRequest[*dispatcherpb.CreateSessionRequest](t, &fixture.unaryLog)
	if got := request.GetIdentityUid(); got != "actor-uid" {
		t.Fatalf("CreateSession identity = %v; want only actor-uid", got)
	}
	if got := request.GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironmentUid(); got != "box-uid" {
		t.Fatalf("CreateSession placement = %v; want only box-uid", got)
	}
}

func TestCreateSamplerSessionWithoutEnvironmentNeedsOnlyDispatcher(t *testing.T) {
	dispatcher := &createSessionFixture{}
	env := listService(map[string]string{}, "sessions", sessionCreateEndpoint(t, dispatcher))
	code, stdout, stderr := invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--identity-uid", "test-identity-uid", "--spec", `{"placement":{"centralSamplerV1":{}},"model":"test-model"}`)
	if code != 0 || stderr != "" {
		t.Fatalf("create: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	request := onlyRequest[*dispatcherpb.CreateSessionRequest](t, &dispatcher.unaryLog)
	central := request.GetSpec().GetPlacement().GetCentralSamplerV1()
	if central == nil || central.ExecutorEnvironmentUid != nil || request.GetIdentityUid() != "test-identity-uid" {
		t.Fatalf("unexpected Session creation request: %v", request)
	}
}

func TestCreateSessionRejectsAmbiguousSelectorsBeforeWriting(t *testing.T) {
	sessions := &createSessionFixture{}
	environments := &environmentFixture{}
	env := environmentVars(environmentEndpoint(t, environments))
	listService(env, "sessions", sessionCreateEndpoint(t, sessions))
	const spec = `{"placement":{"centralSamplerV1":{"executorEnvironmentUid":"original"}}}`
	for _, flags := range [][]string{
		{"--identity", "actor", "--spec", spec},
		{"--environment", "box", "--environment-uid", "original", "--spec", `{"placement":{"centralSamplerV1":{}}}`},
		{"--environment", "box", "--spec", spec},
		{"--environment-uid", "replacement", "--spec", spec},
		{"--environment", "box", "--spec", `{"placement":{"environmentHosted":{"environment":{"name":"other"}}}}`},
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
	listService(env, "sessions", sessionCreateEndpoint(t, sessions))
	code, out, stderr := invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--environment", "environment-one", "--identity-uid", "actor-uid", "--spec", `{"placement":{"centralSamplerV1":{}}}`)
	if code != invocation.ExitRefused || out != "" || !strings.Contains(stderr, "other") || len(received[*dispatcherpb.CreateSessionRequest](&sessions.unaryLog)) != 0 {
		t.Fatalf("mismatched Identity: exit %d, stdout %q, stderr %q", code, out, stderr)
	}
}

func TestCreateSessionFromEnvironmentNamePinsEnvironmentUIDAndIdentity(t *testing.T) {
	environments := &environmentFixture{actingIdentity: &identitypb.Identity{Name: "workspace-agent", Uid: "acting-uid"}}
	sessions := &createSessionFixture{}
	env := environmentVars(environmentEndpoint(t, environments))
	listService(env, "sessions", sessionCreateEndpoint(t, sessions))
	code, stdout, stderr := invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--environment", "environment-one", "--identity-uid", "acting-uid", "--spec", `{"placement":{"environmentHosted":{"harness":"HARNESS_CODEX"}}}`)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "environment-uid-1") || !strings.Contains(stdout, "acting-uid") {
		t.Fatalf("create by name: exit %d, stdout %q, stderr %q; want both resolved UIDs", code, stdout, stderr)
	}
	if lookup := onlyRequest[*environmentpb.GetEnvironmentByNameRequest](t, &environments.unaryLog); lookup.GetName() != "environment-one" {
		t.Fatalf("lookup = %v; want environment-one", lookup)
	}
	request := onlyRequest[*dispatcherpb.CreateSessionRequest](t, &sessions.unaryLog)
	if target := request.GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironmentUid(); target != "environment-uid-1" {
		t.Fatalf("Session placement target = %v; want the resolved Environment", target)
	}
	if identity := request.GetIdentityUid(); identity != "acting-uid" {
		t.Fatalf("Session acting Identity = %v; want the bound Identity", identity)
	}
}

func TestCreateSessionNeverFollowsNameForAPinnedPlacement(t *testing.T) {
	sessions := &createSessionFixture{createErr: status.Error(codes.NotFound, "environment not found")}
	env := listService(map[string]string{}, "sessions", sessionCreateEndpoint(t, sessions))
	code, stdout, stderr := invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--environment", "different", "--identity-uid", "acting-uid", "--spec", `{"placement":{"centralSamplerV1":{"executorEnvironmentUid":"old-uid"}}}`)
	if code != invocation.ExitUsage || !strings.Contains(stderr, "omit --environment") {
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
	listService(env, "sessions", sessionCreateEndpoint(t, sessions))
	code, stdout, stderr := invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--environment", "environment-one", "--spec", `{"placement":{"centralSamplerV1":{}}}`)
	if code != invocation.ExitUsage || stdout != "" || !strings.Contains(stderr, "identity-uid") {
		t.Fatalf("create without pin: exit %d, stdout %q, stderr %q; want refusal before write", code, stdout, stderr)
	}
	if len(received[*dispatcherpb.CreateSessionRequest](&sessions.unaryLog)) != 0 {
		t.Fatal("unpinned acting Identity triggered a Dispatcher write")
	}
}

func TestCreateSessionReportsOriginalPinsWhenDispatcherRefuses(t *testing.T) {
	environments := &environmentFixture{actingIdentity: &identitypb.Identity{Name: "workspace-agent", Uid: "original-identity"}}
	sessions := &createSessionFixture{createErr: status.Error(codes.FailedPrecondition, "environment identity changed")}
	env := environmentVars(environmentEndpoint(t, environments))
	listService(env, "sessions", sessionCreateEndpoint(t, sessions))
	code, stdout, stderr := invoke(env, "session-dispatcher", "create", "58cae82c-453d-4de7-ae5b-17a8f7596077",
		"--environment", "environment-one", "--identity-uid", "original-identity", "--spec", `{"placement":{"centralSamplerV1":{}}}`)
	if code != invocation.ExitRefused || stdout != "" || !strings.Contains(stderr, "environment-uid-1") || !strings.Contains(stderr, "original-identity") {
		t.Fatalf("create after replacement: exit %d, stdout %q, stderr %q; want failure with original UIDs", code, stdout, stderr)
	}
	onlyRequest[*environmentpb.GetEnvironmentByNameRequest](t, &environments.unaryLog)
	request := onlyRequest[*dispatcherpb.CreateSessionRequest](t, &sessions.unaryLog)
	if target := request.GetSpec().GetPlacement().GetCentralSamplerV1().GetExecutorEnvironmentUid(); target != "environment-uid-1" {
		t.Fatalf("central Session target = %v; want the original UID", target)
	}
}

func TestReflectedDispatcher(t *testing.T) {
	fixture := &sessionListFixture{}
	server := fixture.newServer()
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, fixture)
	if err := discovery.Register(server, &dispatcherpb.SessionDispatcherService_ServiceDesc); err != nil {
		t.Fatal(err)
	}
	env := listService(map[string]string{}, "sessions", "http://"+grpcserver.Serve(t, server))
	for _, args := range [][]string{{"WatchSessions", "{}"}, {"ListSessions", `{"unknown":1}`}} {
		code, out, _ := invoke(env, append([]string{"rpc", "sessions"}, args...)...)
		if code != invocation.ExitUsage || out != "" {
			t.Fatalf("invalid call %q: %d %s", args, code, out)
		}
	}
	code, out, errout := invoke(env, "rpc", "sessions")
	var svc descriptorpb.ServiceDescriptorProto
	if err := protojson.Unmarshal([]byte(out), &svc); code != 0 || err != nil || svc.GetName() != "SessionDispatcherService" {
		t.Fatalf("service descriptor: %d %v %s", code, err, errout)
	}
	var watch bool
	for _, method := range svc.GetMethod() {
		if method.GetName() == "WatchSessions" {
			watch = method.GetServerStreaming()
		}
	}
	if !watch {
		t.Fatal("missing streaming method in service descriptor")
	}
	code, out, errout = invoke(env, "rpc", "sessions", "--type", ".agentplane.proto.SessionSpec")
	var spec descriptorpb.DescriptorProto
	if err := protojson.Unmarshal([]byte(out), &spec); code != 0 || err != nil || spec.GetName() != "SessionSpec" || len(spec.Field) == 0 {
		t.Fatalf("imported type descriptor: %d %v %s", code, err, errout)
	}
	code, out, errout = invoke(env, "rpc", "sessions", "GetDispatch")
	var info struct {
		Method struct {
			Name    string
			Options map[string]json.RawMessage
		}
		Input  struct{ Field []struct{ JSONName string } }
		Output struct{ Name string }
	}
	if err := json.Unmarshal([]byte(out), &info); code != 0 || err != nil || info.Method.Name != "GetDispatch" ||
		info.Method.Options["[agentplane.proto.action]"] == nil || len(info.Input.Field) != 1 ||
		info.Input.Field[0].JSONName != "commandId" || info.Output.Name != "GetDispatchResponse" {
		t.Fatalf("method descriptors: %d %v %s %s", code, err, out, errout)
	}
	code, out, errout = invoke(env, "rpc", "sessions", "ListSessions", `{"limit":3,"pageToken":"abc"}`)
	if code != 0 {
		t.Fatalf("call: %d %s %s", code, out, errout)
	}
	got := new(dispatcherpb.ListSessionsResponse)
	if err := protojson.Unmarshal([]byte(out), got); err != nil || got.GetNextPageToken() != "next-page" || len(got.GetSessions()) != 1 {
		t.Fatalf("response %q: %v", out, err)
	}
	central := got.GetSessions()[0].GetPlacement().GetCentralSamplerV1()
	if central == nil || central.ExecutorEnvironmentUid != nil || strings.Contains(out, "executorEnvironmentUid") {
		t.Fatalf("response lost central placement or invented an Environment: %s", out)
	}
	if req := onlyRequest[*dispatcherpb.ListSessionsRequest](t, &fixture.unaryLog); req.GetLimit() != 3 || req.GetPageToken() != "abc" {
		t.Fatalf("request: %v", req)
	}
}

func TestDispatcherReflectionExcludesUnrelatedAPIs(t *testing.T) {
	server := new(sessionListFixture).newServer()
	if err := discovery.Register(server, &dispatcherpb.SessionDispatcherService_ServiceDesc); err != nil {
		t.Fatal(err)
	}
	conn := grpcserver.ConnectInMemory(t, server)
	if _, err := discovery.Service(t.Context(), conn, "grpc.reflection.v1.ServerReflection"); status.Code(err) != codes.NotFound {
		t.Fatalf("reflected unrelated file: %v", err)
	}
}
