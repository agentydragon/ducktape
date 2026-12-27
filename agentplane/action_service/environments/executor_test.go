package environments_test

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/environments"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/executortest"
	serviceexectest "github.com/agentydragon/ducktape/agentplane/action_service/testing/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	"google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/protoadapt"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestEnvironmentReadsForwardRecordedCallerAndExactTarget(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, environments.NewExecutor, false)
	list := requestFor("list", map[string]any{"limit": 7, "page_token": "cursor-1"})
	list.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.CallerIdentity}
	listOutcome, err := executor.Attempt(t.Context(), list)
	if err != nil || listOutcome.State != store.ExecutionSucceeded {
		t.Fatalf("list outcome=%+v error=%v", listOutcome, err)
	}
	if backend.GotList == nil || backend.GotList.GetLimit() != 7 || backend.GotList.GetPageToken() != "cursor-1" {
		t.Fatalf("ListEnvironments request = %v", backend.GotList)
	}
	var listResult struct {
		Items         []json.RawMessage `json:"items"`
		NextPageToken string            `json:"next_page_token"`
	}
	if err := json.Unmarshal(listOutcome.Result, &listResult); err != nil {
		t.Fatalf("decode ListEnvironments result %s: %v", listOutcome.Result, err)
	}
	if len(listResult.Items) != 1 || listResult.NextPageToken != "next-page" {
		t.Fatalf("ListEnvironments result = %s, want one item and next_page_token", listOutcome.Result)
	}

	pageTokenList := requestFor("list", map[string]any{"limit": 7, "page_token": "cursor-2"})
	pageTokenList.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.CallerIdentity}
	pageTokenOutcome, err := executor.Attempt(t.Context(), pageTokenList)
	if err != nil || pageTokenOutcome.State != store.ExecutionSucceeded {
		t.Fatalf("page_token list outcome=%+v error=%v", pageTokenOutcome, err)
	}
	if backend.GotList == nil || backend.GotList.GetLimit() != 7 || backend.GotList.GetPageToken() != "cursor-2" {
		t.Fatalf("canonical ListEnvironments request = %v", backend.GotList)
	}

	legacyList := requestFor("list", map[string]any{"limit": 7, "after": "legacy-cursor"})
	legacyList.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.CallerIdentity}
	legacyOutcome, err := executor.Attempt(t.Context(), legacyList)
	if err != nil || legacyOutcome.State != store.ExecutionFailed || legacyOutcome.Error == nil ||
		legacyOutcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS {
		t.Fatalf("legacy after outcome=%+v error=%v, want invalid arguments", legacyOutcome, err)
	}
	if backend.GotList == nil || backend.GotList.GetPageToken() != "cursor-2" {
		t.Fatalf("legacy after request reached Environment Service with cursor %v", backend.GotList.GetPageToken())
	}
	getOutcome, err := executor.Attempt(t.Context(), requestFor("get", map[string]any{
		"environment_uid": "sandbox-uid-1",
	}))
	if err != nil || getOutcome.State != store.ExecutionSucceeded {
		t.Fatalf("get outcome=%+v error=%v", getOutcome, err)
	}
	if backend.GotGet == nil || backend.GotGet.GetEnvironmentUid() != "sandbox-uid-1" {
		t.Fatalf("GetEnvironment request = %v", backend.GotGet)
	}
}

func TestResumeForwardsRecordedCallerExactTargetAndOpaquePrecondition(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t, ResumeResponse: &environmentpb.ResumeEnvironmentResponse{
		EnvironmentUid: "sandbox-uid-1",
		Outcome:        environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED,
	}}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, environments.NewExecutor, false)
	outcome, err := executor.Attempt(t.Context(), requestFor("resume", map[string]any{
		"environment_uid": "sandbox-uid-1",
		"resume_token":    "opaque-generation-bound-token",
	}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	if backend.GotGet != nil || backend.ResumeCalls != 1 || backend.GotResume == nil || backend.GotResume.GetResumeToken() != "opaque-generation-bound-token" ||
		backend.GotResume.GetEnvironmentUid() != "sandbox-uid-1" {
		t.Fatalf("resume request=%v calls=%d", backend.GotResume, backend.ResumeCalls)
	}
	var response struct {
		Outcome string `json:"outcome"`
	}
	if err := json.Unmarshal(outcome.Result, &response); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if response.Outcome != environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED.String() {
		t.Fatalf("resume outcome=%q", response.Outcome)
	}
}

func TestResumePreservesRPCStatusAndLifecycleDetails(t *testing.T) {
	unknown := &environmentlifecyclepb.WakeAssessment{
		State:  environmentlifecyclepb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN,
		Reason: environmentlifecyclepb.WakeReason_WAKE_REASON_OUTCOME_UNKNOWN,
		Error:  &statuspb.Status{Code: int32(codes.Unavailable), Message: "patch result unknown"},
	}
	denial := &environmentlifecyclepb.ResumeEligibility{
		State:  environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_DENIED,
		Reason: environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_POLICY_DISABLED,
	}
	rateLimit := &environmentlifecyclepb.WakeAssessment{
		State:   environmentlifecyclepb.WakeState_WAKE_STATE_RATE_LIMITED,
		Reason:  environmentlifecyclepb.WakeReason_WAKE_REASON_WAKE_BUDGET_EXHAUSTED,
		RetryAt: timestamppb.New(time.Date(2026, time.November, 1, 12, 0, 0, 0, time.UTC)),
	}
	for _, test := range []struct {
		name   string
		code   codes.Code
		detail protoadapt.MessageV1
	}{
		{"uncertain", codes.Unavailable, unknown},
		{"denied", codes.PermissionDenied, denial},
		{"rate limited", codes.ResourceExhausted, rateLimit},
	} {
		t.Run(test.name, func(t *testing.T) {
			resumeStatus, err := status.New(test.code, "resume refused").WithDetails(test.detail)
			if err != nil {
				t.Fatal(err)
			}
			backend := &serviceexectest.RecordingBackend{T: t, ResumeErr: resumeStatus.Err()}
			executor := serviceexectest.NewDelegatedExecutor(t, backend, environments.NewExecutor, false, grpc.ChainUnaryInterceptor(actionstatus.Mark))
			outcome, err := executor.Attempt(t.Context(), requestFor("resume", map[string]any{
				"environment_uid": "sandbox-uid-1",
				"resume_token":    "opaque-generation-bound-token",
			}))
			if err != nil || outcome.State != store.ExecutionSucceeded || backend.ResumeCalls != 1 {
				t.Fatalf("resume outcome=%+v error=%v calls=%d", outcome, err, backend.ResumeCalls)
			}
			var reply actionstatus.Result
			if err := json.Unmarshal(outcome.Result, &reply); err != nil || reply.RPCError.Code != code.Code(test.code).String() || len(reply.RPCError.Details) != 1 {
				t.Fatalf("resume reply %s: %v", outcome.Result, err)
			}
			var detail anypb.Any
			if err := protojson.Unmarshal(reply.RPCError.Details[0], &detail); err != nil || !proto.Equal(&detail, resumeStatus.Proto().Details[0]) {
				t.Fatalf("detail %v: %v", &detail, err)
			}
		})
	}
}

func TestServiceProfileResumesTheExactEnvironmentWithTheAdmittedToken(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t}
	executor := serviceexectest.NewServiceProfileExecutor(t, backend, environments.NewExecutor, nil, false)
	request := requestFor("resume", map[string]any{
		"environment_uid": "sandbox-uid-1", "resume_token": "persisted-token",
	})
	request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
	outcome, err := executor.Attempt(t.Context(), request)
	want := &environmentpb.ResumeEnvironmentRequest{
		EnvironmentUid: "sandbox-uid-1", ResumeToken: "persisted-token",
	}
	if err != nil || outcome.State != store.ExecutionSucceeded || !proto.Equal(backend.GotResume, want) {
		t.Fatalf("outcome=%+v error=%v ResumeEnvironment request=%v", outcome, err, backend.GotResume)
	}
}

func requestFor(action string, args any) store.ExecutionRequest {
	return serviceexectest.RequestForGroup("environments", action, args)
}

func TestExecutorOffersOnlyEnvironmentActions(t *testing.T) {
	executor, err := environments.NewExecutor(serviceexectest.Peers{}, serviceexectest.Peers{
		Environment: environmentpb.NewEnvironmentServiceClient(nil),
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	actions := executor.Actions()
	executortest.AssertProperties(t, actions["get"].InputSchema, []string{"environment_uid"}, []string{"environment_uid"})
	fields := []string{"environment_uid", "resume_token"}
	executortest.AssertProperties(t, actions["resume"].InputSchema, fields, fields)
	if actions["resume"].CheckArguments(t.Context(), map[string]any{"environment_uid": "uid", "resume_token": strings.Repeat("x", 2049)}) == nil {
		t.Fatal("oversized resume token accepted")
	}
	list := actions["list"]
	executortest.AssertProperties(t, list.InputSchema, []string{"limit", "page_token"}, []string{"limit"})
	for _, args := range []map[string]any{{"limit": 1}, {"limit": 100, "page_token": "cursor-1"}, {"limit": 1, "page_token": ""}} {
		if err := list.CheckArguments(t.Context(), args); err != nil {
			t.Errorf("list rejected %v: %v", args, err)
		}
	}
	for _, args := range []map[string]any{{"limit": 0}, {"limit": 101}, {"limit": 1, "after": "old"}, {"limit": 1, "page_token": "cursor-1", "after": "old"}} {
		if list.CheckArguments(t.Context(), args) == nil {
			t.Errorf("list admitted %v", args)
		}
	}
	got := slices.Sorted(maps.Keys(actions))
	if want := []string{"get", "list", "resume"}; !slices.Equal(got, want) {
		t.Fatalf("offered actions = %v, want %v", got, want)
	}
	for _, action := range got {
		for _, mode := range []executionprofile.Mode{executionprofile.CallerIdentity, executionprofile.ActionService} {
			if !executor.SupportsExecutionProfile(action, mode) {
				t.Errorf("action %s does not support %s", action, mode)
			}
		}
	}
}
