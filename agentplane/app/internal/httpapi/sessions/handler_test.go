package sessions

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentydragon/ducktape/agentplane/app/publicconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestCreateSessionTargetWireCompatibility(t *testing.T) {
	var jsonRequest, binaryRequest apppb.CreateSessionRequest
	if err := protojson.Unmarshal([]byte(`{"environmentUid":"abc"}`), &jsonRequest); err != nil {
		t.Fatal(err)
	}
	// Previous browser client: length-delimited string at field 3.
	if err := proto.Unmarshal([]byte{0x1a, 3, 'a', 'b', 'c'}, &binaryRequest); err != nil {
		t.Fatal(err)
	}
	if jsonRequest.GetEnvironmentUid() != "abc" || !proto.Equal(&binaryRequest, &jsonRequest) {
		t.Fatalf("targets: JSON %q, binary %q", jsonRequest.GetEnvironmentUid(), binaryRequest.GetEnvironmentUid())
	}
}

func TestLegacyCreateSessionCounter(t *testing.T) {
	reader := metrics.Global(t)
	handler := NewHandler(Dependencies{})
	assertCount := func(want float64) {
		t.Helper()
		got := metrics.Scalars(t, reader)
		if count, present := got[legacyCreateRequestsMetric]; !present || count != want {
			t.Fatalf("legacy request counter: got %v (present: %v), want %v", count, present, want)
		}
	}
	assertCount(0)
	// Use requests that fail validation before looking up any dependencies. Even refused
	// requests show that a legacy caller is still active.
	spec := &structpb.Struct{}
	script := structpb.NewNullValue()
	for _, test := range []struct {
		request *apppb.CreateSessionRequest
		want    float64
	}{
		{&apppb.CreateSessionRequest{Overrides: &apppb.SessionOverrides{}}, 0},
		{&apppb.CreateSessionRequest{}, 0},
		{&apppb.CreateSessionRequest{Spec: spec}, 1},
		{&apppb.CreateSessionRequest{SetupScript: script}, 2},
		{&apppb.CreateSessionRequest{Spec: spec, SetupScript: script}, 3},
		{&apppb.CreateSessionRequest{Spec: spec, Overrides: &apppb.SessionOverrides{}}, 4},
	} {
		if _, err := handler.CreateSession(t.Context(), test.request); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("CreateSession error = %v, want InvalidArgument", err)
		}
		assertCount(test.want)
	}
}

func TestSessionDefaultsMergeExplicitFieldsAndHonorSetupPresence(t *testing.T) {
	environmentPresets := map[string]*publicconfig.EnvironmentPreset{"work": {SessionPreset: proto.String("default")}}
	sessionPresets := map[string]*publicconfig.SessionPreset{
		"default": {
			Harness: sessionpb.Harness_HARNESS_CODEX.Enum(), Model: proto.String("model-a"), Cwd: proto.String("/state/workspaces/{session_id}"),
			ReasoningEffort: proto.String("high"), Instructions: proto.String("from preset"), SetupScript: proto.String("setup"),
		},
	}
	environment := &environmentpb.EnvironmentDescriptor{Name: "environment", Uid: "environment-uid", Configuration: &environmentpb.EnvironmentConfiguration{Preset: proto.String("work")}}
	defaults, setup, err := sessionDefaults(environmentPresets, sessionPresets, environment, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if defaults.GetPlacement().GetEnvironmentHosted().GetHarness() != sessionpb.Harness_HARNESS_CODEX || defaults.GetModel() != "model-a" || defaults.GetReasoningEffort() != "high" || setup == nil || *setup != "setup" {
		t.Fatalf("unexpected preset defaults: spec=%v setup=%v", defaults, setup)
	}
	// A per-Session model choice must not change the next Session's inherited model.
	override, err := structpb.NewStruct(map[string]any{"model": "model-b"})
	if err != nil {
		t.Fatal(err)
	}
	local, err := parseSessionSpec(defaults, override)
	if err != nil {
		t.Fatal(err)
	}
	if local.GetModel() != "model-b" || defaults.GetModel() != "model-a" || local.GetReasoningEffort() != "high" {
		t.Fatalf("model override: local=%v defaults=%v", local, defaults)
	}
	fields, err := structpb.NewStruct(map[string]any{"model": "", "instructions": "request"})
	if err != nil {
		t.Fatal(err)
	}
	merged, err := parseSessionSpec(defaults, fields)
	if err != nil {
		t.Fatal(err)
	}
	merged.Cwd = replaceSessionID(merged.GetCwd(), "b351b316-fdc4-4f50-a642-758992ae3323")
	if merged.GetModel() != "" || merged.GetInstructions() != "request" || merged.GetCwd() != "/state/workspaces/b351b316-fdc4-4f50-a642-758992ae3323" {
		t.Fatalf("request did not overlay defaults: %v", merged)
	}
	if _, setup, err = sessionDefaults(environmentPresets, sessionPresets, environment, true, nil); err != nil || setup != nil {
		t.Fatalf("explicit null setup_script should clear preset value; setup=%v err=%v", setup, err)
	}
	requested := "alternate"
	if _, setup, err = sessionDefaults(environmentPresets, sessionPresets, environment, true, &requested); err != nil || setup == nil || *setup != requested {
		t.Fatalf("explicit setup_script should replace preset value; setup=%v err=%v", setup, err)
	}
	missingPreset := &environmentpb.EnvironmentDescriptor{Configuration: &environmentpb.EnvironmentConfiguration{Preset: proto.String("missing")}}
	if _, _, err = sessionDefaults(environmentPresets, sessionPresets, missingPreset, false, nil); err == nil {
		t.Fatal("unknown Environment preset was accepted")
	}
}

func TestSessionRPCErrorClassifiesWithoutHTTP(t *testing.T) {
	for _, test := range []struct {
		name       string
		err        error
		wantCode   codes.Code
		wantDetail string
	}{
		{"environment missing", status.Error(codes.NotFound, "demo"), codes.NotFound, "demo"},
		{"canceled", context.Canceled, codes.Canceled, "canceled"},
		{"deadline", context.DeadlineExceeded, codes.DeadlineExceeded, "Environment service could not look up the Environment"},
		{"resource exhausted", status.Error(codes.ResourceExhausted, "quota"), codes.ResourceExhausted, "quota"},
		{"grpc aborted", fmt.Errorf("upstream: %w", status.Error(codes.Aborted, "aborted")), codes.Aborted, "aborted"},
		{"grpc already exists", status.Error(codes.AlreadyExists, "existing"), codes.AlreadyExists, "existing"},
		{"grpc internal", status.Error(codes.Internal, "private-upstream-diagnostic"), codes.Internal, "Environment service could not look up the Environment"},
		{"unknown error", errors.New("private-upstream-diagnostic"), codes.Unavailable, "Environment service could not look up the Environment"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := status.Convert(sessionRPCError(test.err, "Environment service could not look up the Environment"))
			if got.Code() != test.wantCode || !strings.Contains(got.Message(), test.wantDetail) || strings.Contains(got.Message(), "private-upstream-diagnostic") {
				t.Fatalf("got %v, want %v containing %q without private details", got, test.wantCode, test.wantDetail)
			}
		})
	}
}

func TestSessionRPCErrorNamesUnconfirmedDispatcherCreation(t *testing.T) {
	operation := "Session Dispatcher could not confirm Session creation; check this attempt before retrying"
	got := status.Convert(sessionRPCError(status.Error(codes.Unavailable, "private-upstream-diagnostic"), operation))
	if got.Code() != codes.Unavailable || !strings.Contains(got.Message(), operation) || strings.Contains(got.Message(), "private-upstream-diagnostic") {
		t.Fatalf("unexpected Dispatcher error: %v", got)
	}
}

func TestCentralSamplerPresetUsesEnvironmentUIDAsExecutor(t *testing.T) {
	environment := &environmentpb.EnvironmentDescriptor{
		Name: "environment", Uid: "current-uid",
		Configuration: &environmentpb.EnvironmentConfiguration{Preset: proto.String("work")},
	}
	defaults, _, err := sessionDefaults(
		map[string]*publicconfig.EnvironmentPreset{"work": {SessionPreset: proto.String("central")}},
		map[string]*publicconfig.SessionPreset{"central": {Harness: sessionpb.Harness_HARNESS_CENTRAL_SAMPLER.Enum()}},
		environment, false, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	got := defaults.GetPlacement().GetCentralSamplerV1().GetExecutorEnvironmentUid()
	if got != "current-uid" {
		t.Fatalf("central sampler placement lost the Environment incarnation: %v", defaults.GetPlacement())
	}
}

func TestSessionIdentityUUID(t *testing.T) {
	const v7 = "018f4e32-6632-7e7f-83dd-7f90ccf84f68"
	for _, input := range []string{v7, "018F4E3266327E7F83DD7F90CCF84F68"} {
		id, err := validateSessionID(input)
		if err != nil || id.String() != v7 {
			t.Fatalf("validateSessionID(%q) = %v, %v", input, id, err)
		}
	}
	if _, err := validateSessionID("00000000-0000-0000-0000-000000000000"); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("zero Session ID: got %v, want InvalidArgument", err)
	}
}
