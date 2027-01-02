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
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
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

func TestSessionDefaultsMergeExplicitFieldsAndHonorSetupPresence(t *testing.T) {
	environmentPresets := map[string]*publicconfig.EnvironmentPreset{"work": {SessionPreset: proto.String("default")}}
	sessionPresets := map[string]*publicconfig.SessionPreset{
		"default": {
			Harness: sessionpb.Harness_HARNESS_CODEX.Enum(), Model: proto.String("model-a"), Cwd: proto.String("/state/workspaces/{session_id}"),
			ReasoningEffort: proto.String("high"), Instructions: proto.String("from preset"), SetupScript: proto.String("setup"),
		},
	}
	environment := &environmentpb.EnvironmentDescriptor{Name: "environment", Uid: "environment-uid", Configuration: &environmentpb.EnvironmentConfiguration{Preset: proto.String("work")}}
	defaults, setup, _, err := sessionDefaults(environmentPresets, sessionPresets, environment, nil, sessionOverrides{typed: &apppb.SessionOverrides{}})
	if err != nil {
		t.Fatal(err)
	}
	if defaults.GetPlacement().GetEnvironmentHosted().GetHarness() != sessionpb.Harness_HARNESS_CODEX || defaults.GetModel() != "model-a" || defaults.GetReasoningEffort() != "high" || setup == nil || *setup != "setup" {
		t.Fatalf("unexpected preset defaults: spec=%v setup=%v", defaults, setup)
	}
	// A per-Session model choice must not change the next Session's inherited model.
	override := sessionOverrides{typed: &apppb.SessionOverrides{Model: new("model-b")}}
	local := override.apply(defaults)
	if local.GetModel() != "model-b" || defaults.GetModel() != "model-a" || local.GetReasoningEffort() != "high" {
		t.Fatalf("model override: local=%v defaults=%v", local, defaults)
	}
	override.typed = &apppb.SessionOverrides{Model: new(""), Instructions: new("request")}
	merged := override.apply(defaults)
	merged.Cwd = replaceSessionID(merged.GetCwd(), "b351b316-fdc4-4f50-a642-758992ae3323")
	if merged.GetModel() != "" || merged.GetInstructions() != "request" || merged.GetCwd() != "/state/workspaces/b351b316-fdc4-4f50-a642-758992ae3323" {
		t.Fatalf("request did not overlay defaults: %v", merged)
	}
	if _, setup, _, err = sessionDefaults(environmentPresets, sessionPresets, environment, nil, sessionOverrides{typed: &apppb.SessionOverrides{}, setupWasSet: true}); err != nil || setup != nil {
		t.Fatalf("explicit null setup_script should clear preset value; setup=%v err=%v", setup, err)
	}
	requested := "alternate"
	if _, setup, _, err = sessionDefaults(environmentPresets, sessionPresets, environment, nil, sessionOverrides{typed: &apppb.SessionOverrides{}, setupWasSet: true, setupScript: &requested}); err != nil || setup == nil || *setup != requested {
		t.Fatalf("explicit setup_script should replace preset value; setup=%v err=%v", setup, err)
	}
	missingPreset := &environmentpb.EnvironmentDescriptor{Configuration: &environmentpb.EnvironmentConfiguration{Preset: proto.String("missing")}}
	if _, _, _, err = sessionDefaults(environmentPresets, sessionPresets, missingPreset, nil, sessionOverrides{typed: &apppb.SessionOverrides{}}); err == nil {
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
	defaults, _, _, err := sessionDefaults(
		map[string]*publicconfig.EnvironmentPreset{"work": {SessionPreset: proto.String("central")}},
		map[string]*publicconfig.SessionPreset{"central": {Harness: sessionpb.Harness_HARNESS_CENTRAL_SAMPLER.Enum()}},
		environment, nil, sessionOverrides{typed: &apppb.SessionOverrides{}},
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
