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
	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"google.golang.org/grpc"

	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/server/testauth"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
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
		{http.MethodPost, "/environment-uids/uid/sessions"},
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(test.method, test.path, nil))
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("%s %s status = %d, want 401; body: %s", test.method, test.path, recorder.Code, recorder.Body.String())
		}
	}
}

type sessionTestPeer struct {
	sandbox      *environmentpb.EnvironmentDescriptor
	opening      *dispatcherpb.CreateSessionRequest
	id           uuid.UUID
	calls        []string
	failThread   bool
	failOpen     error
	dispatchSpan trace.SpanContext
	reply        *dispatcherpb.CreateSessionResponse
}

func sessionTestSandbox() *environmentpb.EnvironmentDescriptor {
	return &environmentpb.EnvironmentDescriptor{
		Target:        &identitypb.EnvironmentTarget{Namespace: "test-sandboxes", Name: "demo", Uid: "uid"},
		Configuration: &environmentpb.EnvironmentConfiguration{Preset: proto.String("work")},
		IdentityName:  proto.String("demo-identity"), IdentityUid: proto.String("identity-uid"),
	}
}

func (p *sessionTestPeer) GetEnvironment(_ context.Context, request *environmentpb.GetEnvironmentRequest, _ ...grpc.CallOption) (*environmentpb.EnvironmentDescriptor, error) {
	target := request.GetEnvironmentUid()
	identity := p.sandbox.GetTarget()
	if identity == nil || target != identity.GetUid() {
		return nil, status.Error(codes.NotFound, "requested Environment target was replaced or removed")
	}
	return proto.CloneOf(p.sandbox), nil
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

func (p *sessionTestPeer) CreateSession(ctx context.Context, request *dispatcherpb.CreateSessionRequest) (*dispatcherpb.CreateSessionResponse, error) {
	p.calls = append(p.calls, "dispatch")
	p.dispatchSpan = trace.SpanContextFromContext(ctx)
	p.opening = request
	if p.id.String() != request.SessionId {
		return nil, errors.New("Thread not created before dispatch")
	}
	if p.failOpen != nil {
		return nil, p.failOpen
	}
	if p.reply != nil {
		return p.reply, nil
	}
	return &dispatcherpb.CreateSessionResponse{Session: &dispatcherpb.Session{
		SessionId: request.SessionId, Placement: request.Spec.GetPlacement(),
		Status: &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_WAITING},
	}}, nil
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
		ThreadPresets: config.ThreadPresets, Environments: peer, Identities: peer, Dispatcher: peer, ThreadOpener: peer,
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
	peer := &sessionTestPeer{sandbox: sessionTestSandbox()}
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
	var httpSpan, openingSpan, dispatchSpan tracetest.SpanStub
	for _, span := range exporter.GetSpans() {
		switch span.Name {
		case "HTTP POST":
			httpSpan = span
		case "agentplane.dispatcher.create_session":
			dispatchSpan = span
		case "agentplane.session.create":
			openingSpan = span
		}
	}
	if httpSpan.SpanContext.TraceID().String() != "1234567890abcdef1234567890abcdef" ||
		openingSpan.Parent.SpanID() != httpSpan.SpanContext.SpanID() ||
		openingSpan.SpanContext.TraceID() != httpSpan.SpanContext.TraceID() ||
		peer.dispatchSpan.TraceID() != openingSpan.SpanContext.TraceID() ||
		dispatchSpan.Parent.SpanID() != openingSpan.SpanContext.SpanID() || peer.dispatchSpan.SpanID() != dispatchSpan.SpanContext.SpanID() {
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
		{"null overrides", `{"model":null,"reasoningEffort":null,"instructions":null}`, `,"setup_script":null`, nil, sessionpb.Harness_HARNESS_CODEX, "", "", ""},
		{"omitted", `{}`, "", new("setup"), sessionpb.Harness_HARNESS_CODEX, "preset-model", "preset", "high"},
		{"empty", `{"model":"","instructions":"","reasoning_effort":""}`, `,"setup_script":""`, new(""), sessionpb.Harness_HARNESS_CODEX, "", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := &sessionTestPeer{sandbox: sessionTestSandbox()}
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
			spec := peer.opening.GetSpec()
			if spec.GetPlacement().GetEnvironmentHosted().GetHarness() != test.wantHarness || spec.GetModel() != test.wantModel || spec.GetInstructions() != test.wantInstructions || spec.GetReasoningEffort() != test.wantEffort || spec.GetCwd() != "/work/"+id || !reflect.DeepEqual(peer.opening.SetupScript, test.wantSetup) {
				t.Fatalf("spec %v setup %v", spec, peer.opening.SetupScript)
			}
			if peer.opening.GetIdentity().GetName() != "demo-identity" || peer.opening.GetIdentity().GetUid() != "identity-uid" {
				t.Fatalf("Dispatcher Identity %v", peer.opening.GetIdentity())
			}
			if !reflect.DeepEqual(peer.calls, []string{"thread", "dispatch"}) {
				t.Fatalf("calls %v", peer.calls)
			}
		})
	}
}

func TestSessionGatewayAcceptsCentralPlacementWithoutPreset(t *testing.T) {
	peer := &sessionTestPeer{sandbox: sessionTestSandbox()}
	peer.sandbox.Configuration = nil
	handler, fixture := sessionTestGateway(t, peer)
	body := `{"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_uid":"identity-uid",
 "spec":{"placement":{"centralSamplerV1":{"executorEnvironment":{"uid":"uid"}}}}}`
	response := sessionTestRequest(fixture, handler, http.MethodPost, "/environment-uids/uid/sessions", body)
	target := peer.opening.GetSpec().GetPlacement().GetCentralSamplerV1().GetExecutorEnvironment()
	if response.Code != http.StatusCreated || target.GetName() != "demo" || target.GetUid() != "uid" {
		t.Fatalf("HTTP %d, opening %v: %s", response.Code, peer.opening, response.Body.String())
	}
}

func TestSessionGatewayRejectsStaleIdentityUID(t *testing.T) {
	peer := &sessionTestPeer{sandbox: sessionTestSandbox()}
	handler, fixture := sessionTestGateway(t, peer)
	response := sessionTestRequest(fixture, handler, http.MethodPost, "/environment-uids/uid/sessions", `{"spec":{},"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_uid":"stale"}`)
	if response.Code != http.StatusConflict || len(peer.calls) != 0 {
		t.Fatalf("create against a stale binding = HTTP %d, calls %v", response.Code, peer.calls)
	}
}

func TestSessionGatewayRejectsMismatchedPlacementBeforeEffects(t *testing.T) {
	for _, placement := range []string{
		`{"environment_hosted":{"environment":{"name":"demo"},"harness":"HARNESS_CODEX"}}`,
		`{"environment_hosted":{"environment":{"name":"other","uid":"uid"},"harness":"HARNESS_CODEX"}}`,
		`{"central_sampler_v1":{"executor_environment":{"name":"demo","uid":"stale"}}}`,
		`null`,
	} {
		peer := &sessionTestPeer{sandbox: sessionTestSandbox()}
		handler, fixture := sessionTestGateway(t, peer)
		body := `{"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","sandbox_uid":"uid","spec":{"placement":` + placement + `}}`
		response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", body)
		if response.Code != http.StatusUnprocessableEntity || len(peer.calls) != 0 {
			t.Errorf("placement %s: HTTP %d, effects %v: %s", placement, response.Code, peer.calls, response.Body.String())
		}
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
		`{"spec":{},"setup_script":"` + strings.Repeat("x", sessionhttp.MaxSetupScriptCharacters+1) + `","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","sandbox_uid":"uid"}`,
	} {
		peer := &sessionTestPeer{sandbox: sessionTestSandbox()}
		handler, fixture := sessionTestGateway(t, peer)
		response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", body)
		if response.Code != http.StatusUnprocessableEntity || len(peer.calls) != 0 {
			t.Fatalf("status %d effects %v: %s", response.Code, peer.calls, response.Body.String())
		}
	}
	for _, name := range []string{"Upper", "a-", strings.Repeat("a", reference.MaxSandboxNameLength+1)} {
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

func TestSessionGatewayRequiresDispatcherConfirmation(t *testing.T) {
	const id = "b351b316-fdc4-4f50-a642-758992ae3323"
	for _, session := range []*dispatcherpb.Session{
		nil,
		{SessionId: uuid.NewString(), Placement: sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, &sessionpb.ExactEnvironment{Name: "demo", Uid: "uid"})},
		{SessionId: id, Placement: sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, &sessionpb.ExactEnvironment{Name: "demo", Uid: "other"})},
	} {
		peer := &sessionTestPeer{sandbox: sessionTestSandbox(), reply: &dispatcherpb.CreateSessionResponse{Session: session}}
		handler, fixture := sessionTestGateway(t, peer)
		response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", `{"spec":{},"session_id":"`+id+`","identity_name":"demo-identity","sandbox_uid":"uid"}`)
		var body struct {
			Code   int32
			Detail string
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if response.Code != http.StatusInternalServerError || codes.Code(body.Code) != codes.Unknown || !strings.Contains(body.Detail, id) || !reflect.DeepEqual(peer.calls, []string{"thread", "dispatch"}) {
			t.Errorf("reply %v: HTTP %d, effects %v: %s", session, response.Code, peer.calls, response.Body.String())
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
		{"uid", false, status.Error(codes.Unavailable, "private-upstream-diagnostic"), 503, codes.Unavailable, []string{"thread", "dispatch"}},
		{"uid", false, status.Error(codes.Internal, "private-upstream-diagnostic"), 500, codes.Internal, []string{"thread", "dispatch"}},
		{"uid", false, status.Error(codes.AlreadyExists, "conflict"), 409, codes.AlreadyExists, []string{"thread", "dispatch"}},
		{"uid", false, status.Error(codes.FailedPrecondition, "the named Identity is not the Identity the Sandbox runs as"), 409, codes.FailedPrecondition, []string{"thread", "dispatch"}},
	} {
		peer := &sessionTestPeer{sandbox: sessionTestSandbox(), failThread: test.failThread, failOpen: test.failOpen}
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
	peer := &sessionTestPeer{sandbox: sessionTestSandbox()}
	peer.sandbox.IdentityUid = proto.String("earlier-identity-uid")
	handler, fixture := sessionTestGateway(t, peer)
	response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", `{"spec":{},"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","sandbox_uid":"uid"}`)
	if response.Code != http.StatusConflict || len(peer.calls) != 0 {
		t.Fatalf("create against a stale binding = HTTP %d, calls %v", response.Code, peer.calls)
	}
}

func TestSessionCanonicalizesAcceptedUUIDSpelling(t *testing.T) {
	for _, id := range []string{"B351B316-FDC4-4F50-A642-758992AE3323", "018F4E32-6632-7E7F-83DD-7F90CCF84F68"} {
		peer := &sessionTestPeer{sandbox: sessionTestSandbox()}
		handler, fixture := sessionTestGateway(t, peer)
		response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", `{"session_id":"`+id+`","identity_name":"demo-identity","sandbox_uid":"uid","spec":{}}`)
		if response.Code != http.StatusCreated {
			t.Fatalf("status %d: %s", response.Code, response.Body.String())
		}
		opening := &dispatcherpb.Session{}
		if err := protojson.Unmarshal(response.Body.Bytes(), opening); err != nil {
			t.Fatal(err)
		}
		if opening.GetSessionId() != strings.ToLower(id) {
			t.Fatalf("noncanonical opening identity: %v", opening)
		}
	}
}

func TestSessionRejectsIdentityOtherThanTheSandboxIdentityBeforeEffects(t *testing.T) {
	peer := &sessionTestPeer{sandbox: sessionTestSandbox()}
	handler, fixture := sessionTestGateway(t, peer)
	for _, identity := range []string{`"identity_name":"other-identity",`, ``} {
		response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", `{`+identity+`"session_id":"b351b316-fdc4-4f50-a642-758992ae3323","sandbox_uid":"uid","spec":{}}`)
		if response.Code != http.StatusConflict || len(peer.calls) != 0 {
			t.Fatalf("status %d effects %v: %s", response.Code, peer.calls, response.Body.String())
		}
	}
}

func TestSessionGatewayRejectsZeroBeforeEffects(t *testing.T) {
	peer := &sessionTestPeer{sandbox: sessionTestSandbox()}
	handler, fixture := sessionTestGateway(t, peer)
	response := sessionTestRequest(fixture, handler, http.MethodPost, "/sandboxes/demo/sessions", `{"session_id":"00000000-0000-0000-0000-000000000000","identity_name":"demo-identity","sandbox_uid":"uid","spec":{}}`)
	if response.Code != http.StatusUnprocessableEntity || len(peer.calls) != 0 {
		t.Fatalf("zero Session ID: HTTP %d, calls %v", response.Code, peer.calls)
	}
}
