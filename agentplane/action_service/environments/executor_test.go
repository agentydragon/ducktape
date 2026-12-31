package environments_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	serviceexectest "github.com/agentydragon/ducktape/agentplane/action_service/testing/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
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
	executor := serviceexectest.NewDelegatedExecutor(t, backend, &environmentpb.EnvironmentService_ServiceDesc)
	list := requestFor("ListEnvironments", map[string]any{"limit": 7, "page_token": "cursor-1"})
	list.ExecutionProfile = &action_servicepb.ExecutionProfile{Mode: action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY}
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

	getOutcome, err := executor.Attempt(t.Context(), requestFor("GetEnvironment", map[string]any{
		"environment_uid": "environment-uid-1",
	}))
	if err != nil || getOutcome.State != store.ExecutionSucceeded {
		t.Fatalf("get outcome=%+v error=%v", getOutcome, err)
	}
	if backend.GotGet == nil || backend.GotGet.GetEnvironmentUid() != "environment-uid-1" {
		t.Fatalf("GetEnvironment request = %v", backend.GotGet)
	}
}

func TestResumeForwardsRecordedCallerExactTargetAndOpaquePrecondition(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t, ResumeResponse: &environmentpb.ResumeEnvironmentResponse{
		EnvironmentUid: "environment-uid-1",
		Outcome:        environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED,
	}}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, &environmentpb.EnvironmentService_ServiceDesc)
	outcome, err := executor.Attempt(t.Context(), requestFor("ResumeEnvironment", map[string]any{
		"environment_uid": "environment-uid-1",
		"resume_token":    "opaque-generation-bound-token",
	}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	if backend.GotGet != nil || backend.ResumeCalls != 1 || backend.GotResume == nil || backend.GotResume.GetResumeToken() != "opaque-generation-bound-token" ||
		backend.GotResume.GetEnvironmentUid() != "environment-uid-1" {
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
			executor := serviceexectest.NewDelegatedExecutor(t, backend, &environmentpb.EnvironmentService_ServiceDesc, grpc.ChainUnaryInterceptor(actionstatus.Mark))
			outcome, err := executor.Attempt(t.Context(), requestFor("ResumeEnvironment", map[string]any{
				"environment_uid": "environment-uid-1",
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

func TestServiceProfileResumesTheEnvironmentWithTheAdmittedToken(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t}
	executor := serviceexectest.NewServiceProfileExecutor(t, backend, &environmentpb.EnvironmentService_ServiceDesc)
	request := requestFor("ResumeEnvironment", map[string]any{
		"environment_uid": "environment-uid-1", "resume_token": "persisted-token",
	})
	request.ExecutionProfile = &action_servicepb.ExecutionProfile{Mode: action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE}
	outcome, err := executor.Attempt(t.Context(), request)
	want := &environmentpb.ResumeEnvironmentRequest{
		EnvironmentUid: "environment-uid-1", ResumeToken: "persisted-token",
	}
	if err != nil || outcome.State != store.ExecutionSucceeded || !proto.Equal(backend.GotResume, want) {
		t.Fatalf("outcome=%+v error=%v ResumeEnvironment request=%v", outcome, err, backend.GotResume)
	}
}

func requestFor(action string, args any) store.ExecutionRequest {
	return serviceexectest.RequestForGroup("environments", action, args)
}

func TestServiceProfileCreatesAndDeletes(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t}
	executor := serviceexectest.NewServiceProfileExecutor(t, backend, &environmentpb.EnvironmentService_ServiceDesc)
	args := map[string]any{
		"name": "work", "acting_identity_uid": serviceexectest.CallerUID, "idle_suspend_after": "1800s",
		"spec": map[string]any{
			"workspace":         map[string]any{"volume_uid": serviceexectest.SessionID},
			"harness_store_uid": serviceexectest.CommandID,
			"kubernetes_vm":     map[string]any{},
		},
	}
	profile := &action_servicepb.ExecutionProfile{Mode: action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE}
	args["preset"] = "forged"
	spoof := requestFor("CreateEnvironment", args)
	spoof.ExecutionProfile = profile
	if out, err := executor.Attempt(t.Context(), spoof); backend.GotCreate != nil || err == nil && out.State == store.ExecutionSucceeded {
		t.Fatalf("forwarded an argument the Action omits: %+v, %v", out, err)
	}
	delete(args, "preset")
	create := requestFor("CreateEnvironment", args)
	create.ExecutionProfile = profile
	out, err := executor.Attempt(t.Context(), create)
	got := backend.GotCreate
	if err != nil || out.State != store.ExecutionSucceeded || got == nil || got.Name != "work" || got.GetSpec().GetKubernetesVm() == nil ||
		got.ActingIdentityUid != serviceexectest.CallerUID || got.GetSpec().GetWorkspace().GetVolumeUid() != serviceexectest.SessionID ||
		got.GetSpec().GetHarnessStoreUid() != serviceexectest.CommandID || got.IdleSuspendAfter.AsDuration() != 30*time.Minute || got.Preset != nil {
		t.Fatalf("create: %+v, %v, request %v", out, err, got)
	}
	remove := requestFor("DeleteEnvironment", map[string]any{"environment_uid": serviceexectest.CommandID})
	remove.ExecutionProfile = profile
	out, err = executor.Attempt(t.Context(), remove)
	if err != nil || out.State != store.ExecutionSucceeded || backend.GotDelete.GetEnvironmentUid() != serviceexectest.CommandID {
		t.Fatalf("delete: %+v, %v, request %v", out, err, backend.GotDelete)
	}
}

// volumeOwnerUID is the Identity the test Volume belongs to.
const volumeOwnerUID = "33333333-3333-4333-8333-333333333333"

func volumeArguments() map[string]any {
	return map[string]any{
		"uid": serviceexectest.CommandID, "pool_uid": serviceexectest.SessionID, "identity_uid": volumeOwnerUID,
		"purpose": "VOLUME_PURPOSE_WORKSPACE", "layout": "VOLUME_LAYOUT_DIRECTORY_TREE", "capacity_bytes": "9007199254740993",
	}
}

func TestServiceProfileForwardsPoolReadsAndExactVolumeRetries(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t}
	executor := serviceexectest.NewServiceProfileExecutor(t, backend, &environmentpb.EnvironmentService_ServiceDesc)
	request := requestFor("CreateVolume", volumeArguments())
	request.ExecutionProfile = &action_servicepb.ExecutionProfile{Mode: action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE}
	pool := requestFor("GetStoragePool", map[string]any{"name": "builds"})
	pool.ExecutionProfile = request.ExecutionProfile
	if outcome, err := executor.Attempt(t.Context(), pool); err != nil || outcome.State != store.ExecutionSucceeded || backend.GotPool.GetName() != "builds" {
		t.Fatalf("outcome=%+v error=%v GetStoragePool request=%v", outcome, err, backend.GotPool)
	}
	want := &environmentpb.CreateVolumeRequest{
		Uid: serviceexectest.CommandID, PoolUid: serviceexectest.SessionID, IdentityUid: volumeOwnerUID,
		Purpose:       volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		Layout:        volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE,
		CapacityBytes: 9007199254740993,
	}
	for range 2 {
		backend.CreatedVolume = nil
		outcome, err := executor.Attempt(t.Context(), request)
		if err != nil || outcome.State != store.ExecutionSucceeded || !proto.Equal(backend.CreatedVolume, want) {
			t.Fatalf("outcome=%+v error=%v CreateVolume request=%v", outcome, err, backend.CreatedVolume)
		}
		var result struct {
			Volume struct {
				Purpose    string `json:"purpose"`
				Layout     string `json:"layout"`
				Capacity   string `json:"capacity_bytes"`
				Kubernetes struct {
					State    string `json:"state"`
					ClaimUID string `json:"claim_uid"`
				} `json:"kubernetes"`
			} `json:"volume"`
		}
		if err := json.Unmarshal(outcome.Result, &result); err != nil {
			t.Fatal(err)
		}
		v := result.Volume
		if v.Purpose != want.Purpose.String() || v.Layout != want.Layout.String() || v.Capacity != "9007199254740993" ||
			v.Kubernetes.State != "KUBERNETES_VOLUME_STATE_PENDING" || v.Kubernetes.ClaimUID != "pinned" {
			t.Fatalf("unexpected volume response %s", outcome.Result)
		}
	}
}

func TestUnprofiledStorageDelegatesToRecordedCaller(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, &environmentpb.EnvironmentService_ServiceDesc)
	request := requestFor("GetStoragePool", map[string]any{"name": "builds"})
	create := requestFor("CreateVolume", volumeArguments())
	outcome, err := executor.Attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionSucceeded || backend.GotPool.GetName() != "builds" {
		t.Fatalf("outcome=%+v error=%v GetStoragePool request=%v", outcome, err, backend.GotPool)
	}
	outcome, err = executor.Attempt(t.Context(), create)
	if err != nil || outcome.State != store.ExecutionSucceeded || backend.CreatedVolume.GetUid() != serviceexectest.CommandID {
		t.Fatalf("outcome=%+v error=%v CreateVolume request=%v", outcome, err, backend.CreatedVolume)
	}
}

func TestEnvironmentExecutionProfiles(t *testing.T) {
	executor, err := serviceexectest.Compile(&environmentpb.EnvironmentService_ServiceDesc, nil, new(grpc.ClientConn))
	if err != nil {
		t.Fatal(err)
	}
	for action := range executor.Actions() {
		for _, mode := range []action_servicepb.ExecutionProfileMode{action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY, action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE} {
			if !executor.SupportsExecutionProfile(action, mode) {
				t.Errorf("action %s does not support %s", action, mode)
			}
		}
	}
}
