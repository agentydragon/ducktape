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

	"connectrpc.com/connect"
	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"

	sessionhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/sessions"
	"github.com/agentydragon/ducktape/agentplane/app/publicconfig"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"

	"google.golang.org/grpc"

	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/server/testauth"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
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

const sessionProcedure = "/upstream/app" + apppb.AppService_CreateSession_FullMethodName

func TestSessionRoutesRequireCallerAuthentication(t *testing.T) {
	authentication, err := auth.New(auth.Config{})
	if err != nil {
		t.Fatal(err)
	}
	server := newHTTPServer(authentication)
	(&sessionhttp.Handler{}).RegisterRoutes(server)
	handler := server.Handler(authentication)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, sessionProcedure, nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated session creation: %d", recorder.Code)
	}
}

type sessionTestPeer struct {
	environment  *environmentpb.EnvironmentDescriptor
	opening      *dispatcherpb.CreateSessionRequest
	id           uuid.UUID
	calls        []string
	failMetadata bool
	failOpen     error
	dispatchSpan trace.SpanContext
	reply        *dispatcherpb.CreateSessionResponse
}

func sessionTestEnvironment() *environmentpb.EnvironmentDescriptor {
	return &environmentpb.EnvironmentDescriptor{
		Name: "demo", Uid: "uid",
		Configuration: &environmentpb.EnvironmentConfiguration{Preset: proto.String("work")},
		IdentityUid:   proto.String("identity-uid"),
	}
}

func (p *sessionTestPeer) GetEnvironment(_ context.Context, request *environmentpb.GetEnvironmentRequest, _ ...grpc.CallOption) (*environmentpb.GetEnvironmentResponse, error) {
	if request.GetEnvironmentUid() != p.environment.GetUid() {
		return nil, status.Error(codes.NotFound, "requested Environment target was replaced or removed")
	}
	return &environmentpb.GetEnvironmentResponse{Environment: proto.CloneOf(p.environment)}, nil
}

func (p *sessionTestPeer) GetIdentity(_ context.Context, request *policypb.GetIdentityRequest, _ ...grpc.CallOption) (*policypb.GetIdentityResponse, error) {
	if (request.GetName() == "") == (request.GetUid() == "") ||
		(request.GetName() != "" && request.GetName() != "demo-identity") ||
		(request.GetUid() != "" && request.GetUid() != "identity-uid") {
		return nil, status.Error(codes.NotFound, "Identity not found")
	}
	return &policypb.GetIdentityResponse{Identity: &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Name: "demo-identity", Uid: "identity-uid"}}}, nil
}

func (p *sessionTestPeer) OpenSessionMetadata(_ context.Context, id uuid.UUID) error {
	p.calls = append(p.calls, "metadata")
	p.id = id
	if p.failMetadata {
		return errors.New("database unavailable")
	}
	return nil
}

func (p *sessionTestPeer) CreateSession(ctx context.Context, request *dispatcherpb.CreateSessionRequest) (*dispatcherpb.CreateSessionResponse, error) {
	p.calls = append(p.calls, "dispatch")
	p.dispatchSpan = trace.SpanContextFromContext(ctx)
	p.opening = request
	if p.id.String() != request.SessionId {
		return nil, errors.New("Session metadata not created before dispatch")
	}
	if p.failOpen != nil {
		return nil, p.failOpen
	}
	if p.reply != nil {
		return p.reply, nil
	}
	return &dispatcherpb.CreateSessionResponse{Session: &dispatcherpb.Session{
		SessionId: request.SessionId, Placement: request.Spec.GetPlacement(),
		Status: &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_MATERIALIZATION_WAITING},
	}}, nil
}

func sessionTestHandler(t *testing.T, peer *sessionTestPeer) (http.Handler, *testauth.Fixture) {
	t.Helper()
	fixture := testauth.New(t)
	authentication := fixture.Auth
	server := newHTTPServer(authentication)
	handler := sessionhttp.NewHandler(sessionhttp.Dependencies{
		EnvironmentPresets: map[string]*publicconfig.EnvironmentPreset{"work": {SessionPreset: proto.String("default")}},
		SessionPresets: map[string]*publicconfig.SessionPreset{
			"default": {
				Harness: sessionpb.Harness_HARNESS_CODEX.Enum(), Model: proto.String("preset-model"), Cwd: proto.String("/work/{session_id}"),
				ReasoningEffort: proto.String("high"), Instructions: proto.String("preset"), SetupScript: proto.String("setup"),
			},
			"test-sampler": {
				Harness: sessionpb.Harness_HARNESS_CENTRAL_SAMPLER.Enum(), Model: proto.String("sampler-model"), Instructions: proto.String("sampler instructions"),
			},
		},
		Environments: peer, Identities: peer, Dispatcher: peer, SessionMetadataOpener: peer,
	})
	handler.RegisterRoutes(server)
	return server.Handler(authentication), fixture
}

func sessionTestRequest(fixture *testauth.Fixture, handler http.Handler, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if fixture != nil {
		fixture.Authorize(request)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Connect-Protocol-Version", "1")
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
	peer := &sessionTestPeer{environment: sessionTestEnvironment()}
	routes, fixture := sessionTestHandler(t, peer)
	handler := appHTTPHandler(routes)
	request := httptest.NewRequest(http.MethodPost, sessionProcedure, strings.NewReader(`{"overrides":{},"environmentUid":"uid","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_uid":"identity-uid"}`))
	fixture.Authorize(request)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Connect-Protocol-Version", "1")
	request.Header.Set("traceparent", "00-1234567890abcdef1234567890abcdef-1234567890abcdef-01")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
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

func TestSessionConnectPreservesPresetPresenceAndWireContract(t *testing.T) {
	id := "b351b316-fdc4-4f50-a642-758992ae3323"
	for _, test := range []struct {
		name, overrides                         string
		wantSetup                               *string
		wantHarness                             sessionpb.Harness
		wantModel, wantInstructions, wantEffort string
	}{
		{"typed omitted", `"overrides":{}`, new("setup"), sessionpb.Harness_HARNESS_CODEX, "preset-model", "preset", "high"},
		{"typed clear", `"overrides":{"model":"","reasoningEffort":"","instructions":"","clearSetupScript":{}}`, nil, sessionpb.Harness_HARNESS_CODEX, "", "", ""},
		{"typed empty setup", `"overrides":{"model":"selected","setupScript":""}`, new(""), sessionpb.Harness_HARNESS_CODEX, "selected", "preset", "high"},
	} {
		t.Run(test.name, func(t *testing.T) {
			peer := &sessionTestPeer{environment: sessionTestEnvironment()}
			handler, fixture := sessionTestHandler(t, peer)
			body := `{"environmentUid":"uid","session_id":"` + id + `","identity_uid":"identity-uid",` + test.overrides + `}`
			response := sessionTestRequest(fixture, handler, sessionProcedure, body)
			if response.Code != http.StatusOK {
				t.Fatalf("POST status %d: %s", response.Code, response.Body.String())
			}
			opening := &apppb.CreateSessionResponse{}
			if err := protojson.Unmarshal(response.Body.Bytes(), opening); err != nil {
				t.Fatal(err)
			}
			if opening.GetSession().GetSessionId() != id || opening.GetSession().GetStatus().GetMaterialization() != dispatcherpb.SessionStatus_MATERIALIZATION_WAITING {
				t.Fatalf("unexpected response %v", opening)
			}
			spec := peer.opening.GetSpec()
			if spec.GetPlacement().GetEnvironmentHosted().GetHarness() != test.wantHarness || spec.GetModel() != test.wantModel || spec.GetInstructions() != test.wantInstructions || spec.GetReasoningEffort() != test.wantEffort || spec.GetCwd() != "/work/"+id || !reflect.DeepEqual(peer.opening.SetupScript, test.wantSetup) {
				t.Fatalf("spec %v setup %v", spec, peer.opening.SetupScript)
			}
			if peer.opening.GetIdentityUid() != "identity-uid" {
				t.Fatalf("Dispatcher identity_uid = %q, want identity-uid", peer.opening.GetIdentityUid())
			}
			if !reflect.DeepEqual(peer.calls, []string{"metadata", "dispatch"}) {
				t.Fatalf("calls %v", peer.calls)
			}
		})
	}
}

func TestTypedSessionOverridesRejectInvalidRequestsBeforeOpening(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
	}{
		{"legacy spec without overrides", `"spec":{}`},
		{"legacy setup without overrides", `"spec":{},"setupScript":"setup"`},
		{"untyped setup value", `"overrides":{"setupScript":false}`},
		{"both setup operations", `"overrides":{"setupScript":"","clearSetupScript":{}}`},
		{"cleared placement", `"overrides":{"clearPlacement":{}}`},
		{"different Environment", `"overrides":{"placement":{"centralSamplerV1":{"executorEnvironmentUid":"another"}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := &sessionTestPeer{environment: sessionTestEnvironment()}
			handler, fixture := sessionTestHandler(t, peer)
			body := `{"environmentUid":"uid","sessionId":"b351b316-fdc4-4f50-a642-758992ae3323","identityUid":"identity-uid",` + tc.fields + `}`
			response := sessionTestRequest(fixture, handler, sessionProcedure, body)
			if response.Code != http.StatusBadRequest || len(peer.calls) != 0 {
				t.Fatalf("POST status %d, side effects %v: %s", response.Code, peer.calls, response.Body.String())
			}
		})
	}
}

func TestSessionConnectRejectsSamplerWithEnvironmentBeforeOpening(t *testing.T) {
	for _, tc := range []struct{ name, fields string }{
		{"fixed executor", `"overrides":{"placement":{"centralSamplerV1":{"executorEnvironmentUid":"uid"}}}`},
		{"empty executor", `"overrides":{"placement":{"centralSamplerV1":{"executorEnvironmentUid":""}}}`},
		{"explicit Sampler placement", `"overrides":{"placement":{"centralSamplerV1":{}}}`},
		{"Sampler preset", `"sessionPreset":"test-sampler","overrides":{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := &sessionTestPeer{environment: sessionTestEnvironment()}
			handler, fixture := sessionTestHandler(t, peer)
			body := `{"environmentUid":"uid","sessionId":"b351b316-fdc4-4f50-a642-758992ae3323","identityUid":"identity-uid",` + tc.fields + `}`
			response := sessionTestRequest(fixture, handler, sessionProcedure, body)
			if response.Code != http.StatusBadRequest || len(peer.calls) != 0 {
				t.Fatalf("create returned HTTP %d and called %v: %s", response.Code, peer.calls, response.Body)
			}
		})
	}
}

func TestSessionConnectRejectsStaleIdentityUID(t *testing.T) {
	peer := &sessionTestPeer{environment: sessionTestEnvironment()}
	handler, fixture := sessionTestHandler(t, peer)
	response := sessionTestRequest(fixture, handler, sessionProcedure, `{"overrides":{},"environmentUid":"uid","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_uid":"stale"}`)
	if response.Code != http.StatusBadRequest || len(peer.calls) != 0 {
		t.Fatalf("create against a stale binding = HTTP %d, calls %v", response.Code, peer.calls)
	}
}

func TestSessionConnectRejectsMismatchedPlacementBeforeEffects(t *testing.T) {
	for _, placement := range []string{
		`{"environment_hosted":{"environment":{"name":"demo"},"harness":"HARNESS_CODEX"}}`,
		`{"environment_hosted":{"environmentUid":"stale","harness":"HARNESS_CODEX"}}`,
		`{"central_sampler_v1":{"executor_environment_uid":"stale"}}`,
	} {
		peer := &sessionTestPeer{environment: sessionTestEnvironment()}
		handler, fixture := sessionTestHandler(t, peer)
		body := `{"environmentUid":"uid","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_uid":"identity-uid","overrides":{"placement":` + placement + `}}`
		response := sessionTestRequest(fixture, handler, sessionProcedure, body)
		if response.Code != http.StatusBadRequest || len(peer.calls) != 0 {
			t.Errorf("placement %s: HTTP %d, effects %v: %s", placement, response.Code, peer.calls, response.Body.String())
		}
	}
}

func TestSessionConnectRejectsBeforeEffects(t *testing.T) {
	for _, body := range []string{
		`{"environmentUid":"uid","session_id":"invalid","identity_uid":"identity-uid","overrides":{}}`,
		`{"environmentUid":"uid","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_uid":"identity-uid"}`,

		`{"overrides":{"model":42},"environmentUid":"uid","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_uid":"identity-uid"}`,
		`{"overrides":{"setupScript":false},"environmentUid":"uid","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_uid":"identity-uid"}`,
		`{"overrides":{"setupScript":"` + strings.Repeat("x", sessionhttp.MaxSetupScriptCharacters+1) + `"},"environmentUid":"uid","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_uid":"identity-uid"}`,
	} {
		peer := &sessionTestPeer{environment: sessionTestEnvironment()}
		handler, fixture := sessionTestHandler(t, peer)
		response := sessionTestRequest(fixture, handler, sessionProcedure, body)
		if response.Code != http.StatusBadRequest || len(peer.calls) != 0 {
			t.Fatalf("status %d effects %v: %s", response.Code, peer.calls, response.Body.String())
		}
	}
	peer := &sessionTestPeer{environment: sessionTestEnvironment()}
	handler, fixture := sessionTestHandler(t, peer)
	response := sessionTestRequest(fixture, handler, "/environment-uids/uid/sessions", `{"environmentUid":"uid","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_name":"demo-identity","overrides":{}}`)
	if response.Code != http.StatusNotFound || len(peer.calls) != 0 {
		t.Fatalf("removed route created a Session: %d %v", response.Code, peer.calls)
	}
}

func TestSessionConnectRequiresDispatcherConfirmation(t *testing.T) {
	const id = "b351b316-fdc4-4f50-a642-758992ae3323"
	for _, session := range []*dispatcherpb.Session{
		nil,
		{SessionId: uuid.NewString(), Placement: sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, "uid")},
		{SessionId: id, Placement: sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, "other")},
	} {
		peer := &sessionTestPeer{environment: sessionTestEnvironment(), reply: &dispatcherpb.CreateSessionResponse{Session: session}}
		handler, fixture := sessionTestHandler(t, peer)
		response := sessionTestRequest(fixture, handler, sessionProcedure, `{"overrides":{},"environmentUid":"uid","session_id":"`+id+`","identity_uid":"identity-uid"}`)
		var body struct {
			Code    string
			Message string
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if response.Code != http.StatusInternalServerError || body.Code != "unknown" || !strings.Contains(body.Message, id) || !reflect.DeepEqual(peer.calls, []string{"metadata", "dispatch"}) {
			t.Errorf("reply %v: HTTP %d, effects %v: %s", session, response.Code, peer.calls, response.Body.String())
		}
	}
}

func TestSessionConnectPreservesConflictAndUncertainOutcomes(t *testing.T) {
	for _, test := range []struct {
		uid          string
		failMetadata bool
		failOpen     error
		wantHTTP     int
		wantCode     codes.Code
		wantCalls    []string
	}{
		{"old-uid", false, nil, 404, codes.NotFound, nil},
		{"uid", true, nil, 503, codes.Unavailable, []string{"metadata"}},
		{"uid", false, status.Error(codes.DeadlineExceeded, "private-upstream-diagnostic"), 504, codes.DeadlineExceeded, []string{"metadata", "dispatch"}},
		{"uid", false, status.Error(codes.Unavailable, "private-upstream-diagnostic"), 503, codes.Unavailable, []string{"metadata", "dispatch"}},
		{"uid", false, status.Error(codes.Internal, "private-upstream-diagnostic"), 500, codes.Internal, []string{"metadata", "dispatch"}},
		{"uid", false, status.Error(codes.AlreadyExists, "conflict"), 409, codes.AlreadyExists, []string{"metadata", "dispatch"}},
		{"uid", false, status.Error(codes.FailedPrecondition, "the named Identity is not the Identity the Environment runs as"), 400, codes.FailedPrecondition, []string{"metadata", "dispatch"}},
	} {
		peer := &sessionTestPeer{environment: sessionTestEnvironment(), failMetadata: test.failMetadata, failOpen: test.failOpen}
		handler, fixture := sessionTestHandler(t, peer)
		response := sessionTestRequest(fixture, handler, sessionProcedure, `{"overrides":{},"environmentUid":"`+test.uid+`","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_uid":"identity-uid"}`)
		var body struct {
			Code    string
			Message string
		}
		if strings.Contains(response.Body.String(), "private-upstream-diagnostic") {
			t.Fatal("upstream diagnostics escaped the server boundary")
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if response.Code != test.wantHTTP || body.Code != connect.Code(test.wantCode).String() || body.Message == "" || !reflect.DeepEqual(peer.calls, test.wantCalls) {
			t.Fatalf("status %d body %+v calls %v", response.Code, body, peer.calls)
		}
	}
}

func TestSessionConnectRefusesARecreatedIdentityBeforeWritingSessionMetadata(t *testing.T) {
	peer := &sessionTestPeer{environment: sessionTestEnvironment()}
	peer.environment.IdentityUid = proto.String("earlier-identity-uid")
	handler, fixture := sessionTestHandler(t, peer)
	response := sessionTestRequest(fixture, handler, sessionProcedure, `{"overrides":{},"environmentUid":"uid","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","identity_uid":"earlier-identity-uid"}`)
	if response.Code != http.StatusBadRequest || len(peer.calls) != 0 {
		t.Fatalf("create against a stale binding = HTTP %d, calls %v", response.Code, peer.calls)
	}
}

func TestSessionCanonicalizesAcceptedUUIDSpelling(t *testing.T) {
	for _, id := range []string{"B351B316-FDC4-4F50-A642-758992AE3323", "018F4E32-6632-7E7F-83DD-7F90CCF84F68"} {
		peer := &sessionTestPeer{environment: sessionTestEnvironment()}
		handler, fixture := sessionTestHandler(t, peer)
		response := sessionTestRequest(fixture, handler, sessionProcedure, `{"environmentUid":"uid","session_id":"`+id+`","identity_uid":"identity-uid","overrides":{}}`)
		if response.Code != http.StatusOK {
			t.Fatalf("status %d: %s", response.Code, response.Body.String())
		}
		opening := &apppb.CreateSessionResponse{}
		if err := protojson.Unmarshal(response.Body.Bytes(), opening); err != nil {
			t.Fatal(err)
		}
		if opening.GetSession().GetSessionId() != strings.ToLower(id) {
			t.Fatalf("noncanonical opening identity: %v", opening)
		}
	}
}

func TestSessionRejectsIdentityOtherThanTheEnvironmentIdentityBeforeEffects(t *testing.T) {
	peer := &sessionTestPeer{environment: sessionTestEnvironment()}
	handler, fixture := sessionTestHandler(t, peer)
	for _, identity := range []string{`"identity_uid":"other-identity",`, ``} {
		response := sessionTestRequest(fixture, handler, sessionProcedure, `{`+identity+`"environmentUid":"uid","session_id":"b351b316-fdc4-4f50-a642-758992ae3323","overrides":{}}`)
		if response.Code != http.StatusBadRequest || len(peer.calls) != 0 {
			t.Fatalf("status %d effects %v: %s", response.Code, peer.calls, response.Body.String())
		}
	}
}

func TestSessionConnectRejectsZeroBeforeEffects(t *testing.T) {
	peer := &sessionTestPeer{environment: sessionTestEnvironment()}
	handler, fixture := sessionTestHandler(t, peer)
	response := sessionTestRequest(fixture, handler, sessionProcedure, `{"environmentUid":"uid","session_id":"00000000-0000-0000-0000-000000000000","identity_uid":"identity-uid","overrides":{}}`)
	if response.Code != http.StatusBadRequest || len(peer.calls) != 0 {
		t.Fatalf("zero Session ID: HTTP %d, calls %v", response.Code, peer.calls)
	}
}

func TestSessionConnectCreatesSamplerWithoutEnvironment(t *testing.T) {
	const id = "b351b316-fdc4-4f50-a642-758992ae3323"
	for _, tc := range []struct {
		name, args string
		code       int
		message    string
	}{
		{name: "preset defaults", args: `"identityUid":"identity-uid","sessionPreset":"test-sampler","overrides":{}`, code: http.StatusOK},
		{name: "missing Identity", args: `"sessionPreset":"test-sampler","overrides":{}`, code: http.StatusBadRequest, message: "identity_uid is required"},
		{name: "missing live Identity", args: `"identityUid":"missing","sessionPreset":"test-sampler","overrides":{}`, code: http.StatusNotFound, message: "Identity not found"},
		{name: "unknown preset", args: `"identityUid":"identity-uid","sessionPreset":"missing","overrides":{}`, code: http.StatusBadRequest, message: "unknown SessionPreset"},
		{name: "hosted placement", args: `"identityUid":"identity-uid","overrides":{"placement":{"environmentHosted":{"environmentUid":"uid","harness":"HARNESS_CODEX"}}}`, code: http.StatusBadRequest, message: "requires central_sampler_v1"},
		{name: "fixed executor", args: `"identityUid":"identity-uid","overrides":{"placement":{"centralSamplerV1":{"executorEnvironmentUid":"uid"}}}`, code: http.StatusBadRequest, message: "cannot select an Environment"},
		{name: "setup script", args: `"identityUid":"identity-uid","sessionPreset":"test-sampler","overrides":{"setupScript":"echo hello"}`, code: http.StatusBadRequest, message: "cannot set setup_script or cwd"},
		{name: "cwd even when empty", args: `"identityUid":"identity-uid","sessionPreset":"test-sampler","overrides":{"cwd":""}`, code: http.StatusBadRequest, message: "cannot set setup_script or cwd"},
		{name: "hosted preset", args: `"identityUid":"identity-uid","sessionPreset":"default","overrides":{}`, code: http.StatusBadRequest, message: "requires an Environment"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peer := &sessionTestPeer{}
			handler, fixture := sessionTestHandler(t, peer)
			response := sessionTestRequest(fixture, handler, sessionProcedure, `{"sessionId":"`+id+`",`+tc.args+`}`)
			if response.Code != tc.code || !strings.Contains(response.Body.String(), tc.message) {
				t.Fatalf("POST status %d: %s, want status %d and %q", response.Code, response.Body, tc.code, tc.message)
			}
			if tc.code != http.StatusOK {
				if len(peer.calls) != 0 {
					t.Fatalf("refused create called %v", peer.calls)
				}
				return
			}
			spec := peer.opening.GetSpec()
			central := spec.GetPlacement().GetCentralSamplerV1()
			if central == nil || central.ExecutorEnvironmentUid != nil || spec.GetCwd() != "" || peer.opening.SetupScript != nil ||
				spec.GetInstructions() != "sampler instructions" || spec.GetModel() != "sampler-model" || peer.opening.GetIdentityUid() != "identity-uid" {
				t.Fatalf("opening = %v, want Sampler defaults without the hosted cwd default", peer.opening)
			}
		})
	}
}
