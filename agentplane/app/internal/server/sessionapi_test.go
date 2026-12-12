package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	sessionhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/sessions"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"google.golang.org/grpc"

	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/server/testauth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/sessionclient"
	"github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestSessionRoutesRequireCallerAuthentication(t *testing.T) {
	authentication, err := auth.New(auth.Config{})
	if err != nil {
		t.Fatal(err)
	}
	server := newHTTPServer(authentication)
	if err := (&sessionhttp.Handler{}).RegisterRoutes(server); err != nil {
		t.Fatal(err)
	}
	handler := server.Handler(authentication)
	for _, test := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/sandboxes/demo/sessions"},
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(test.method, test.path, nil))
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("%s %s status = %d, want 401; body: %s", test.method, test.path, recorder.Code, recorder.Body.String())
		}
	}
}

var (
	_ sessionhttp.SessionOpener = (*sessionclient.SessionClient)(nil)
	_ sessionhttp.ThreadOpener  = (*threads.Store)(nil)
)

type sessionTestPeer struct {
	sandbox      *environmentpb.EnvironmentDescriptor
	spec         *sessionpb.SessionSpec
	setup        *string
	identity     *identitypb.Identity
	id           uuid.UUID
	calls        []string
	failThread   bool
	failOpen     error
	dispatchSpan trace.SpanContext
}

func (p *sessionTestPeer) GetEnvironment(_ context.Context, request *environmentpb.GetEnvironmentRequest, _ ...grpc.CallOption) (*environmentpb.EnvironmentDescriptor, error) {
	target := request.GetTarget()
	identity := p.sandbox.GetTarget()
	if identity == nil || target.GetName() != identity.GetName() || target.GetNamespace() != identity.GetNamespace() || target.GetUid() != identity.GetUid() {
		return nil, status.Error(codes.NotFound, "requested Environment target was replaced or removed")
	}
	described := proto.CloneOf(p.sandbox)
	described.IdentityName = proto.String("demo-identity")
	if described.IdentityUid == nil {
		described.IdentityUid = proto.String("identity-uid")
	}
	return described, nil
}

func (p *sessionTestPeer) GetIdentity(_ context.Context, request *policypb.GetIdentityRequest, _ ...grpc.CallOption) (*policypb.GetIdentityResponse, error) {
	if request.GetName() != "demo-identity" {
		return nil, status.Error(codes.NotFound, "Identity not found")
	}
	return &policypb.GetIdentityResponse{Identity: &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Name: "demo-identity", Uid: "identity-uid"}}}, nil
}

func (p *sessionTestPeer) OpenThread(_ context.Context, id uuid.UUID) error {
	p.calls = append(p.calls, "thread")
	p.id = id
	if p.failThread {
		return errors.New("database unavailable")
	}
	return nil
}

func (p *sessionTestPeer) CreateSession(ctx context.Context, name, uid string, identity *identitypb.Identity, id uuid.UUID, spec *sessionpb.SessionSpec, setup *string) (*dispatcherpb.Session, error) {
	p.calls = append(p.calls, "dispatch")
	p.dispatchSpan = trace.SpanContextFromContext(ctx)
	p.spec, p.setup, p.identity = spec, setup, identity
	if p.id != id {
		return nil, errors.New("Thread not created before dispatch")
	}
	if p.failOpen != nil {
		return nil, p.failOpen
	}
	return &dispatcherpb.Session{SessionId: id.String(), Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: name, Uid: uid}}}}, Status: &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_WAITING}}, nil
}

func sessionTestGateway(t *testing.T, peer *sessionTestPeer) (http.Handler, *testauth.Fixture) {
	t.Helper()
	fixture := testauth.New(t)
	authentication := fixture.Auth
	config := settings.Config{
		SandboxNamespace: "test-sandboxes",
		SandboxPresets:   map[string]settings.SandboxPreset{"work": {ThreadPreset: "default"}},
		ThreadPresets:    map[string]settings.ThreadPreset{"default": {Harness: "HARNESS_CODEX", Model: "preset-model", CWD: "/work/{session_id}", ReasoningEffort: new("high"), Instructions: "preset", SetupScript: "setup"}},
	}
	server := newHTTPServer(authentication)
	handler := sessionhttp.NewHandler(sessionhttp.Dependencies{
		SandboxNamespace: config.SandboxNamespace, SandboxPresets: config.SandboxPresets,
		ThreadPresets: config.ThreadPresets, Environments: peer, Identities: peer, SessionOpener: peer, ThreadOpener: peer,
	})
	if err := handler.RegisterRoutes(server); err != nil {
		t.Fatal(err)
	}
	return server.Handler(authentication), fixture
}

func sessionTestRequest(fixture *testauth.Fixture, handler http.Handler, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if fixture != nil {
		fixture.Authorize(request)
	}
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestSessionPreservesHTTPTraceToDispatcher(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})
	peer := &sessionTestPeer{sandbox: &environmentpb.EnvironmentDescriptor{Target: &identitypb.EnvironmentTarget{Namespace: "test-sandboxes", Name: "demo", Uid: "uid"}}}
	gateway, fixture := sessionTestGateway(t, peer)
	handler := appHTTPHandler(gateway)
	request := httptest.NewRequest(http.MethodPost, "/sandboxes/demo/sessions", strings.NewReader(`{"spec":{},"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","sandbox_uid":"uid"}`))
	fixture.Authorize(request)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("traceparent", "00-1234567890abcdef1234567890abcdef-1234567890abcdef-01")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("POST status %d: %s", response.Code, response.Body.String())
	}
	var httpSpan, openingSpan tracetest.SpanStub
	for _, span := range exporter.GetSpans() {
		switch span.Name {
		case "HTTP POST":
			httpSpan = span
		case "agentplane.session.create":
			openingSpan = span
		}
	}
	if httpSpan.SpanContext.TraceID().String() != "1234567890abcdef1234567890abcdef" ||
		openingSpan.Parent.SpanID() != httpSpan.SpanContext.SpanID() ||
		openingSpan.SpanContext.TraceID() != httpSpan.SpanContext.TraceID() ||
		peer.dispatchSpan.TraceID() != openingSpan.SpanContext.TraceID() ||
		peer.dispatchSpan.SpanID() != openingSpan.SpanContext.SpanID() {
		t.Fatalf("HTTP span %v, opening span %v (parent %v), Dispatcher context %v", httpSpan.SpanContext, openingSpan.SpanContext, openingSpan.Parent, peer.dispatchSpan)
	}
}

func TestSessionGatewayPreservesPresetPresenceAndWireContract(t *testing.T) {
	id := "b351b316-fdc4-4f50-a642-758992ae3323"
	for _, test := range []struct {
		name, spec, setup                       string
		wantSetup                               *string
		wantHarness                             sessionpb.Harness
		wantModel, wantInstructions, wantEffort string
	}{
		{"omitted", `{}`, "", new("setup"), sessionpb.Harness_HARNESS_CODEX, "preset-model", "preset", "high"},
		{"empty", `{"model":"","instructions":"","reasoning_effort":""}`, `,"setup_script":""`, new(""), sessionpb.Harness_HARNESS_CODEX, "", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := &sessionTestPeer{sandbox: &environmentpb.EnvironmentDescriptor{Target: &identitypb.EnvironmentTarget{Namespace: "test-sandboxes", Name: "demo", Uid: "uid"}, Configuration: &environmentpb.EnvironmentConfiguration{Preset: proto.String("work")}}}
			handler, fixture := sessionTestGateway(t, peer)
			body := `{"session_id":"` + id + `","identity_name":"demo-identity","sandbox_uid":"uid","spec":` + test.spec + test.setup + `}`
			response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", body)
			if response.Code != http.StatusCreated {
				t.Fatalf("POST status %d: %s", response.Code, response.Body.String())
			}
			opening := &dispatcherpb.Session{}
			if err := protojson.Unmarshal(response.Body.Bytes(), opening); err != nil {
				t.Fatal(err)
			}
			if opening.GetSessionId() != id || opening.GetStatus().GetMaterialization() != dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_WAITING {
				t.Fatalf("unexpected response %v", opening)
			}
			if peer.spec.GetPlacement().GetEnvironmentHosted().GetHarness() != test.wantHarness || peer.spec.GetModel() != test.wantModel || peer.spec.GetInstructions() != test.wantInstructions || peer.spec.GetReasoningEffort() != test.wantEffort || peer.spec.GetCwd() != "/work/"+id || !reflect.DeepEqual(peer.setup, test.wantSetup) {
				t.Fatalf("spec %v setup %v", peer.spec, peer.setup)
			}
			if peer.identity.GetName() != "demo-identity" || peer.identity.GetUid() != "identity-uid" {
				t.Fatalf("Dispatcher Identity %v", peer.identity)
			}
			if !reflect.DeepEqual(peer.calls, []string{"thread", "dispatch"}) {
				t.Fatalf("calls %v", peer.calls)
			}
		})
	}
}

func TestSessionGatewayRejectsBeforeEffects(t *testing.T) {
	for _, body := range []string{
		`{"session_id":"invalid","identity_name":"demo-identity","sandbox_uid":"uid","spec":{}}`,
		`{"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","sandbox_uid":"uid"}`,
		`{"spec":{},"session_id":"b351b316-fdc4-4f50-a642-758992ae3323"}`,
		`{"spec":{"unknown":true},"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","sandbox_uid":"uid"}`,
		`{"spec":{"model":42},"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","sandbox_uid":"uid"}`,
		`{"spec":{},"setup_script":false,"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","sandbox_uid":"uid"}`,
		`{"spec":{},"setup_script":"` + strings.Repeat("x", sessionclient.MaxSetupScriptCharacters+1) + `","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","sandbox_uid":"uid"}`,
	} {
		peer := &sessionTestPeer{sandbox: &environmentpb.EnvironmentDescriptor{Target: &identitypb.EnvironmentTarget{Namespace: "test-sandboxes", Name: "demo", Uid: "uid"}}}
		handler, fixture := sessionTestGateway(t, peer)
		response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", body)
		if response.Code != http.StatusUnprocessableEntity || len(peer.calls) != 0 {
			t.Fatalf("status %d effects %v: %s", response.Code, peer.calls, response.Body.String())
		}
	}
	for _, name := range []string{"Upper", "a-", strings.Repeat("a", sandboxapi.MaxSandboxNameLength+1)} {
		peer := &sessionTestPeer{}
		path := "/sandboxes/" + name + "/sessions"
		body := `{"spec":{},"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","sandbox_uid":"uid"}`
		handler, fixture := sessionTestGateway(t, peer)
		response := sessionTestRequest(fixture, handler, http.MethodPost, path, body)
		if response.Code != http.StatusUnprocessableEntity || len(peer.calls) != 0 {
			t.Fatalf("invalid Sandbox name %q: status %d effects %v: %s", name, response.Code, peer.calls, response.Body.String())
		}
	}
}

func TestSessionGatewayPreservesConflictAndUncertainOutcomes(t *testing.T) {
	for _, test := range []struct {
		uid        string
		failThread bool
		failOpen   error
		wantHTTP   int
		wantCode   codes.Code
		wantCalls  []string
	}{
		{"old-uid", false, nil, 404, codes.NotFound, nil},
		{"uid", true, nil, 503, codes.Unavailable, []string{"thread"}},
		{"uid", false, status.Error(codes.DeadlineExceeded, "private-upstream-diagnostic"), 504, codes.DeadlineExceeded, []string{"thread", "dispatch"}},
		{"uid", false, &sessionclient.SessionNotFoundError{SessionID: uuid.New(), Sandbox: "demo"}, 500, codes.Unknown, []string{"thread", "dispatch"}},
		{"uid", false, status.Error(codes.Unavailable, "private-upstream-diagnostic"), 503, codes.Unavailable, []string{"thread", "dispatch"}},
		{"uid", false, status.Error(codes.Internal, "private-upstream-diagnostic"), 500, codes.Internal, []string{"thread", "dispatch"}},
		{"uid", false, status.Error(codes.AlreadyExists, "conflict"), 409, codes.AlreadyExists, []string{"thread", "dispatch"}},
		{"uid", false, status.Error(codes.FailedPrecondition, "the named Identity is not the Identity the Sandbox runs as"), 409, codes.FailedPrecondition, []string{"thread", "dispatch"}},
	} {
		peer := &sessionTestPeer{sandbox: &environmentpb.EnvironmentDescriptor{Target: &identitypb.EnvironmentTarget{Namespace: "test-sandboxes", Name: "demo", Uid: "uid"}}, failThread: test.failThread, failOpen: test.failOpen}
		handler, fixture := sessionTestGateway(t, peer)
		response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", `{"spec":{},"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","sandbox_uid":"`+test.uid+`"}`)
		var body struct {
			Code   int32
			Detail string
		}
		if strings.Contains(response.Body.String(), "private-upstream-diagnostic") {
			t.Fatal("upstream diagnostics escaped the server boundary")
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if response.Code != test.wantHTTP || codes.Code(body.Code) != test.wantCode || body.Detail == "" || !reflect.DeepEqual(peer.calls, test.wantCalls) {
			t.Fatalf("status %d body %+v calls %v", response.Code, body, peer.calls)
		}
	}
}

func TestSessionGatewayRefusesARecreatedIdentityBeforeWritingThreadMetadata(t *testing.T) {
	peer := &sessionTestPeer{sandbox: &environmentpb.EnvironmentDescriptor{
		Target:      &identitypb.EnvironmentTarget{Namespace: "test-sandboxes", Name: "demo", Uid: "uid"},
		IdentityUid: proto.String("earlier-identity-uid"),
	}}
	handler, fixture := sessionTestGateway(t, peer)
	response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", `{"spec":{},"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","sandbox_uid":"uid"}`)
	if response.Code != http.StatusConflict || len(peer.calls) != 0 {
		t.Fatalf("create against a stale binding = HTTP %d, calls %v", response.Code, peer.calls)
	}
}

func TestSessionCanonicalizesAcceptedUUIDSpelling(t *testing.T) {
	peer := &sessionTestPeer{sandbox: &environmentpb.EnvironmentDescriptor{Target: &identitypb.EnvironmentTarget{Namespace: "test-sandboxes", Name: "demo", Uid: "uid"}}}
	handler, fixture := sessionTestGateway(t, peer)
	response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", `{"session_id":"B351B316-FDC4-4F50-A642-758992AE3323","identity_name":"demo-identity","sandbox_uid":"uid","spec":{}}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", response.Code, response.Body.String())
	}
	opening := &dispatcherpb.Session{}
	if err := protojson.Unmarshal(response.Body.Bytes(), opening); err != nil {
		t.Fatal(err)
	}
	if opening.GetSessionId() != "b351b316-fdc4-4f50-a642-758992ae3323" {
		t.Fatalf("noncanonical opening identity: %v", opening)
	}
}

func TestSessionRejectsIdentityOtherThanTheSandboxIdentityBeforeEffects(t *testing.T) {
	peer := &sessionTestPeer{sandbox: &environmentpb.EnvironmentDescriptor{Target: &identitypb.EnvironmentTarget{Namespace: "test-sandboxes", Name: "demo", Uid: "uid"}}}
	handler, fixture := sessionTestGateway(t, peer)
	for _, identity := range []string{`"identity_name":"other-identity",`, ``} {
		response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", `{`+identity+`"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","sandbox_uid":"uid","spec":{}}`)
		if response.Code != http.StatusConflict || len(peer.calls) != 0 {
			t.Fatalf("status %d effects %v: %s", response.Code, peer.calls, response.Body.String())
		}
	}
}
