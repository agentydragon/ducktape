package serviceexec_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	envcontract "github.com/agentydragon/ducktape/agentplane/action_service/environments/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/protoadapt"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestEnvironmentReadsForwardRecordedCallerAndExactTarget(t *testing.T) {
	backend := &delegatedBackend{testing: t}
	executor := newDelegatedExecutorForGroup(t, backend, "environments")
	list := requestFor("list", map[string]any{"limit": 7, "page_token": "cursor-1"})
	list.Action.Group = envcontract.GroupEnvironments
	list.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.CallerIdentity}
	listOutcome, err := executor.Attempt(t.Context(), list)
	if err != nil || listOutcome.State != store.ExecutionSucceeded {
		t.Fatalf("list outcome=%+v error=%v", listOutcome, err)
	}
	if backend.gotList == nil || backend.gotList.GetLimit() != 7 || backend.gotList.GetPageToken() != "cursor-1" {
		t.Fatalf("ListEnvironments request = %v", backend.gotList)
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
	pageTokenList.Action.Group = envcontract.GroupEnvironments
	pageTokenList.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.CallerIdentity}
	pageTokenOutcome, err := executor.Attempt(t.Context(), pageTokenList)
	if err != nil || pageTokenOutcome.State != store.ExecutionSucceeded {
		t.Fatalf("page_token list outcome=%+v error=%v", pageTokenOutcome, err)
	}
	if backend.gotList == nil || backend.gotList.GetLimit() != 7 || backend.gotList.GetPageToken() != "cursor-2" {
		t.Fatalf("canonical ListEnvironments request = %v", backend.gotList)
	}

	legacyList := requestFor("list", map[string]any{"limit": 7, "after": "legacy-cursor"})
	legacyList.Action.Group = envcontract.GroupEnvironments
	legacyList.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.CallerIdentity}
	legacyOutcome, err := executor.Attempt(t.Context(), legacyList)
	if err != nil || legacyOutcome.State != store.ExecutionFailed || legacyOutcome.Error == nil ||
		legacyOutcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS {
		t.Fatalf("legacy after outcome=%+v error=%v, want invalid arguments", legacyOutcome, err)
	}
	if backend.gotList == nil || backend.gotList.GetPageToken() != "cursor-2" {
		t.Fatalf("legacy after request reached Environment Service with cursor %v", backend.gotList.GetPageToken())
	}
	getOutcome, err := executor.Attempt(t.Context(), requestFor("get", map[string]any{
		"target": map[string]string{"namespace": testCallerNamespace, "name": "sandbox-one", "uid": "sandbox-uid-1"},
	}))
	if err != nil || getOutcome.State != store.ExecutionSucceeded {
		t.Fatalf("get outcome=%+v error=%v", getOutcome, err)
	}
	if backend.gotGet == nil || backend.gotGet.GetTarget().GetNamespace() != testCallerNamespace || backend.gotGet.GetTarget().GetName() != "sandbox-one" ||
		backend.gotGet.GetTarget().GetUid() != "sandbox-uid-1" {
		t.Fatalf("GetEnvironment request = %v", backend.gotGet)
	}
}

func TestResumeForwardsRecordedCallerExactTargetAndOpaquePrecondition(t *testing.T) {
	backend := &delegatedBackend{testing: t, resumeResponse: &environmentpb.ResumeEnvironmentResponse{
		Target:  &identitypb.EnvironmentTarget{Namespace: testCallerNamespace, Name: "sandbox-one", Uid: "sandbox-uid-1"},
		Outcome: environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED,
	}}
	executor := newDelegatedExecutorForGroup(t, backend, envcontract.GroupEnvironments)
	outcome, err := executor.Attempt(t.Context(), requestFor("resume", map[string]any{
		"target":       map[string]string{"namespace": testCallerNamespace, "name": "sandbox-one", "uid": "sandbox-uid-1"},
		"resume_token": "opaque-generation-bound-token",
	}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	if backend.resumeCalls != 1 || backend.gotResume == nil || backend.gotResume.GetResumeToken() != "opaque-generation-bound-token" ||
		backend.gotResume.GetTarget().GetNamespace() != testCallerNamespace || backend.gotResume.GetTarget().GetName() != "sandbox-one" ||
		backend.gotResume.GetTarget().GetUid() != "sandbox-uid-1" {
		t.Fatalf("resume request=%v calls=%d", backend.gotResume, backend.resumeCalls)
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

func TestResumeFailureKeepsTheBackendsLifecycleDetailsAndMapsToAnErrorKind(t *testing.T) {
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
		state  store.ExecutionState
		kind   action_servicepb.ExecutionErrorKind
		want   *action_servicepb.ResumeFailure
	}{
		{
			name: "an unknown reply is not replayed", code: codes.Unavailable, detail: unknown, state: store.ExecutionUnknown,
			kind: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_EXECUTION_OUTCOME_UNKNOWN,
			want: &action_servicepb.ResumeFailure{GrpcCode: code.Code_UNAVAILABLE, WakeAssessment: unknown},
		},
		{
			name: "a policy denial is a backend refusal", code: codes.PermissionDenied, detail: denial, state: store.ExecutionFailed,
			kind: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED,
			want: &action_servicepb.ResumeFailure{GrpcCode: code.Code_PERMISSION_DENIED, ResumeEligibility: denial},
		},
		{
			name: "a rate limit keeps the wake assessment's retry time", code: codes.ResourceExhausted, detail: rateLimit, state: store.ExecutionFailed,
			kind: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CAPACITY_EXHAUSTED,
			want: &action_servicepb.ResumeFailure{GrpcCode: code.Code_RESOURCE_EXHAUSTED, WakeAssessment: rateLimit},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			resumeStatus, err := status.New(test.code, "private backend detail").WithDetails(test.detail)
			if err != nil {
				t.Fatal(err)
			}
			backend := &delegatedBackend{testing: t, resumeErr: resumeStatus.Err()}
			executor := newDelegatedExecutorForGroup(t, backend, envcontract.GroupEnvironments)
			outcome, err := executor.Attempt(t.Context(), requestFor("resume", map[string]any{
				"target":       map[string]string{"namespace": testCallerNamespace, "name": "sandbox-one", "uid": "sandbox-uid-1"},
				"resume_token": "opaque-generation-bound-token",
			}))
			if err != nil || outcome.State != test.state || backend.resumeCalls != 1 {
				t.Fatalf("resume outcome=%+v error=%v calls=%d; want state %s after one attempt", outcome, err, backend.resumeCalls, test.state)
			}
			if failure := outcome.Error; failure.GetKind() != test.kind || !proto.Equal(failure.GetResume(), test.want) ||
				strings.Contains(failure.String(), "private backend detail") {
				t.Fatalf("resume error = %v, want kind %v with %v and none of the backend's message", failure, test.kind, test.want)
			}
		})
	}
}

func TestServiceProfileResumesTheExactEnvironmentWithTheAdmittedToken(t *testing.T) {
	backend := &delegatedBackend{testing: t}
	executor := newServiceProfileExecutor(t, envcontract.GroupEnvironments, backend, nil)
	request := requestFor(envcontract.ActionResumeEnvironment, map[string]any{
		"target": envcontract.TargetRef{Namespace: testCallerNamespace, Name: testCallerName, UID: "sandbox-uid-1"}, "resume_token": "persisted-token",
	})
	request.Action.Group = envcontract.GroupEnvironments
	request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
	outcome, err := executor.Attempt(t.Context(), request)
	want := &environmentpb.ResumeEnvironmentRequest{
		Target: &identitypb.EnvironmentTarget{Namespace: testCallerNamespace, Name: testCallerName, Uid: "sandbox-uid-1"}, ResumeToken: "persisted-token",
	}
	if err != nil || outcome.State != store.ExecutionSucceeded || !proto.Equal(backend.gotResume, want) {
		t.Fatalf("outcome=%+v error=%v ResumeEnvironment request=%v", outcome, err, backend.gotResume)
	}
}
