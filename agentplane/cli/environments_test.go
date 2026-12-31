package cli

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/protoadapt"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type environmentFixture struct {
	environmentpb.UnimplementedEnvironmentServiceServer
	unaryLog
	actingIdentity *identitypb.Identity
	getErr         error
	descriptor     *environmentpb.EnvironmentDescriptor
	resumeErr      error
}

func (f *environmentFixture) GetEnvironmentByName(
	ctx context.Context,
	request *environmentpb.GetEnvironmentByNameRequest,
) (*environmentpb.GetEnvironmentByNameResponse, error) {
	response, err := f.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: "environment-uid-1",
	})
	if err != nil {
		return nil, err
	}
	return &environmentpb.GetEnvironmentByNameResponse{Environment: response.GetEnvironment()}, nil
}

func (f *environmentFixture) GetEnvironment(
	_ context.Context,
	request *environmentpb.GetEnvironmentRequest,
) (*environmentpb.GetEnvironmentResponse, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.descriptor != nil {
		return &environmentpb.GetEnvironmentResponse{Environment: f.descriptor}, nil
	}
	descriptor := &environmentpb.EnvironmentDescriptor{
		Name: "environment-one",
		Uid:  request.GetEnvironmentUid(),
		ObservedState: &environmentpb.EnvironmentObservedState{
			Readiness: &environmentpb.Readiness{State: environmentpb.ReadinessState_READINESS_STATE_NOT_READY},
		},
	}
	if f.actingIdentity != nil {
		descriptor.IdentityUid = &f.actingIdentity.Uid
	}
	return &environmentpb.GetEnvironmentResponse{Environment: descriptor}, nil
}

func (f *environmentFixture) ResumeEnvironment(_ context.Context, request *environmentpb.ResumeEnvironmentRequest) (*environmentpb.ResumeEnvironmentResponse, error) {
	if f.resumeErr != nil {
		return nil, f.resumeErr
	}
	return &environmentpb.ResumeEnvironmentResponse{
		EnvironmentUid: request.GetEnvironmentUid(),
		Outcome:        environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED,
	}, nil
}

func environmentEndpoint(t *testing.T, fixture *environmentFixture) string {
	t.Helper()
	server := fixture.newServer()
	environmentpb.RegisterEnvironmentServiceServer(server, fixture)
	if err := discovery.Register(server, &environmentpb.EnvironmentService_ServiceDesc); err != nil {
		t.Fatal(err)
	}
	address := grpcserver.Serve(t, server)
	return "http://" + address
}

func environmentVars(endpoint string) map[string]string {
	return listService(map[string]string{"AGENTPLANE_ENVIRONMENTS_CREDENTIAL": testCredential}, "environments", endpoint)
}

func TestEnvironmentGetByNameShowsResolvedUID(t *testing.T) {
	for _, asJSON := range []bool{false, true} {
		fixture := &environmentFixture{}
		args := []string{"environments", "get", "environment-one"}
		want := "uid=environment-uid-1"
		if asJSON {
			args = append([]string{"--json"}, args...)
			want = `"uid":"environment-uid-1"`
		}
		code, stdout, stderr := invoke(environmentVars(environmentEndpoint(t, fixture)), args...)
		if code != 0 || stderr != "" || !strings.Contains(stdout, want) {
			t.Fatalf("get by name: exit %d stdout %q stderr %q; want %s", code, stdout, stderr, want)
		}
		if got := onlyRequest[*environmentpb.GetEnvironmentByNameRequest](t, &fixture.unaryLog).GetName(); got != "environment-one" {
			t.Fatalf("lookup name = %q; want environment-one", got)
		}
	}
}

func TestEnvironmentResumeRequiresOpaqueToken(t *testing.T) {
	for _, tc := range []struct {
		name       string
		flags      []string
		diagnostic string
	}{
		{name: "missing", diagnostic: `required flag(s) "resume-token"`},
		{name: "empty", flags: []string{"--resume-token="}, diagnostic: "--resume-token must not be empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"environments", "resume", "environment-uid-1"}, tc.flags...)
			code, stdout, stderr := invoke(nil, args...)
			if code != invocation.ExitUsage || stdout != "" || !strings.Contains(stderr, tc.diagnostic) {
				t.Fatalf("resume with %s token: exit %d stdout %q stderr %q", tc.name, code, stdout, stderr)
			}
		})
	}
}

func TestEnvironmentResumeUsesExactTargetAndToken(t *testing.T) {
	fixture := &environmentFixture{}
	endpoint := environmentEndpoint(t, fixture)
	code, stdout, stderr := invoke(environmentVars(endpoint), "--json", "environments", "resume", "environment-uid-1", "--resume-token", "opaque-generation-bound-token")
	if code != 0 || stderr != "" {
		t.Fatalf("resume: exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	if len(received[*environmentpb.GetEnvironmentRequest](&fixture.unaryLog)) != 0 || len(received[*environmentpb.GetEnvironmentByNameRequest](&fixture.unaryLog)) != 0 {
		t.Fatal("resume looked up the target before submitting the token")
	}
	request := onlyRequest[*environmentpb.ResumeEnvironmentRequest](t, &fixture.unaryLog)
	if request.GetResumeToken() != "opaque-generation-bound-token" ||
		request.GetEnvironmentUid() != "environment-uid-1" {
		t.Fatalf("ResumeEnvironment request=%v", request)
	}
	if !strings.Contains(stdout, `"outcome":"RESUME_OUTCOME_REQUESTED"`) || strings.Contains(stdout, "ready") {
		t.Fatalf("resume response conflated acceptance and readiness: %q", stdout)
	}
}

func TestEnvironmentReadByUID(t *testing.T) {
	fixture := &environmentFixture{}
	code, stdout, stderr := invoke(environmentVars(environmentEndpoint(t, fixture)), "environments", "get", "--uid", "environment-uid-1")
	if code != 0 || !strings.Contains(stdout, "environment-one uid=environment-uid-1") {
		t.Fatalf("get by UID: exit %d output %q stderr %q", code, stdout, stderr)
	}
}

func TestEnvironmentCommandsRejectRedundantOrEmptySelectors(t *testing.T) {
	fixture := &environmentFixture{}
	env := environmentVars(environmentEndpoint(t, fixture))
	for _, args := range [][]string{
		{"get", "environment-one", "environment-uid-1"},
		{"get", "--uid", "environment-one", "environment-uid-1"},
		{"get", "--uid", ""},
		{"get", ""},
		{"resume", "environment-one", "environment-uid-1", "--resume-token", "observed"},
		{"resume", "", "--resume-token", "observed"},
	} {
		code, out, stderr := invoke(env, append([]string{"environments"}, args...)...)
		if code != invocation.ExitUsage || out != "" {
			t.Errorf("environments %q: exit %d, stdout %q, stderr %q", args, code, out, stderr)
		}
	}
	if len(received[*environmentpb.ResumeEnvironmentRequest](&fixture.unaryLog)) != 0 ||
		len(received[*environmentpb.GetEnvironmentRequest](&fixture.unaryLog)) != 0 ||
		len(received[*environmentpb.GetEnvironmentByNameRequest](&fixture.unaryLog)) != 0 {
		t.Fatal("invalid selectors reached EnvironmentService")
	}
}

func TestEnvironmentResumeFailuresKeepTheBackendsDetails(t *testing.T) {
	for _, tc := range []struct {
		name            string
		code            codes.Code
		message         string
		detail          protoadapt.MessageV1
		wantExit        int
		wantCode        string
		wantMessage     []string
		wantWake        []string
		wantEligibility []string
	}{
		{
			name: "an uncertain reply is reported as unknown and not retried", code: codes.Unavailable, message: "private backend detail",
			detail: &environmentlifecyclepb.WakeAssessment{
				State:  environmentlifecyclepb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN,
				Reason: environmentlifecyclepb.WakeReason_WAKE_REASON_OUTCOME_UNKNOWN,
				Error:  &statuspb.Status{Code: int32(codes.Unavailable), Message: "patch result unknown"},
			},
			wantExit:    invocation.ExitExecutionUnknown,
			wantMessage: []string{"private backend detail"},
			wantWake:    []string{`"state":"WAKE_STATE_OUTCOME_UNKNOWN"`, `"reason":"WAKE_REASON_OUTCOME_UNKNOWN"`, `"message":"patch result unknown"`},
		},
		{
			name: "details that cannot be encoded do not hide an unknown outcome", code: codes.Unavailable, message: "patch result unknown",
			detail: &environmentlifecyclepb.WakeAssessment{
				State:      environmentlifecyclepb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN,
				ObservedAt: &timestamppb.Timestamp{Seconds: 253402300800},
			},
			wantExit:    invocation.ExitExecutionUnknown,
			wantMessage: []string{"patch result unknown", "encode wake assessment"},
		},
		{
			name: "an eligibility denial keeps its reason", code: codes.PermissionDenied, message: "resume denied",
			detail: &environmentlifecyclepb.ResumeEligibility{
				State:  environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_DENIED,
				Reason: environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_POLICY_DISABLED,
			},
			wantExit:        invocation.ExitRefused,
			wantCode:        "PERMISSION_DENIED",
			wantEligibility: []string{`"state":"RESUME_ELIGIBILITY_STATE_DENIED"`, `"reason":"RESUME_ELIGIBILITY_REASON_POLICY_DISABLED"`},
		},
		{
			name: "a rate limit keeps its retry time", code: codes.ResourceExhausted, message: "wake budget exhausted",
			detail: &environmentlifecyclepb.WakeAssessment{
				State:   environmentlifecyclepb.WakeState_WAKE_STATE_RATE_LIMITED,
				Reason:  environmentlifecyclepb.WakeReason_WAKE_REASON_WAKE_BUDGET_EXHAUSTED,
				RetryAt: timestamppb.New(time.Date(2026, time.November, 1, 12, 0, 0, 0, time.UTC)),
			},
			wantExit: invocation.ExitTransient,
			wantWake: []string{`"state":"WAKE_STATE_RATE_LIMITED"`, `"reason":"WAKE_REASON_WAKE_BUDGET_EXHAUSTED"`, `"retry_at":"2026-11-01T12:00:00Z"`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resumeStatus, err := status.New(tc.code, tc.message).WithDetails(tc.detail)
			if err != nil {
				t.Fatal(err)
			}
			fixture := &environmentFixture{resumeErr: resumeStatus.Err()}
			code, stdout, stderr := invoke(environmentVars(environmentEndpoint(t, fixture)), "--json", "environments", "resume", "environment-uid-1", "--resume-token", "opaque-generation-bound-token")
			onlyRequest[*environmentpb.ResumeEnvironmentRequest](t, &fixture.unaryLog)
			if code != tc.wantExit || stdout != "" {
				t.Fatalf("exit %d stdout %q stderr %q, want exit %d", code, stdout, stderr, tc.wantExit)
			}
			failure := errorOf(t, stderr)
			if tc.wantCode != "" && failure.Code != tc.wantCode {
				t.Errorf("error code %q, want %q", failure.Code, tc.wantCode)
			}
			for _, field := range []struct {
				name string
				got  string
				want []string
			}{
				{"message", failure.Message, tc.wantMessage},
				{"wake_assessment", string(failure.WakeAssessment), tc.wantWake},
				{"resume_eligibility", string(failure.ResumeEligibility), tc.wantEligibility},
			} {
				for _, want := range field.want {
					if !strings.Contains(field.got, want) {
						t.Errorf("error %s = %q, want it to contain %s", field.name, field.got, want)
					}
				}
			}
		})
	}
}

func TestEnvironmentGetReturnsCurrentFacts(t *testing.T) {
	fixture := &environmentFixture{}
	endpoint := environmentEndpoint(t, fixture)
	code, stdout, stderr := invoke(environmentVars(endpoint), "--json", "environments", "get", "--uid", "environment-uid-1")
	onlyRequest[*environmentpb.GetEnvironmentRequest](t, &fixture.unaryLog)
	if code != 0 || stderr != "" {
		t.Fatalf("get: exit %d stdout %q stderr %q", code, stdout, stderr)
	}
	if !strings.Contains(stdout, `"readiness":{"state":"READINESS_STATE_NOT_READY"}`) {
		t.Fatalf("get omitted latest readiness facts : %q", stdout)
	}
}

func TestEnvironmentSendsOnlyAConfiguredCredential(t *testing.T) {
	for name, tc := range map[string]struct {
		credential string
		want       []string
	}{
		"a configured credential": {testCredential, []string{"Bearer " + testCredential}},
		"no credential":           {"", nil},
	} {
		t.Run(name, func(t *testing.T) {
			fixture := &environmentFixture{}
			env := environmentVars(environmentEndpoint(t, fixture))
			env["AGENTPLANE_ENVIRONMENTS_CREDENTIAL"] = tc.credential

			code, _, stderr := invoke(env, "--json", "environments", "get", "--uid", "environment-uid-1")
			if code != 0 || stderr != "" {
				t.Fatalf("get: exit %d stderr %q", code, stderr)
			}
			onlyRequest[*environmentpb.GetEnvironmentRequest](t, &fixture.unaryLog)
			if got := fixture.authorization(); !slices.Equal(got, tc.want) {
				t.Fatalf("EnvironmentService authorization=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestEnvironmentsNeedAUsableEndpointOfTheirOwn(t *testing.T) {
	for name, tc := range map[string]struct{ endpoint, wantStderr string }{
		"no endpoint":         {"", "lists no " + environmentpb.EnvironmentService_ServiceDesc.ServiceName},
		"an invalid endpoint": {"not a URL", "must be an http(s) base URL"},
	} {
		t.Run(name, func(t *testing.T) {
			// Nothing listens at the Sessions URL, so a call that reached it would exit 3, not 2.
			env := listService(map[string]string{"AGENTPLANE_SESSIONS_CREDENTIAL": testCredential}, "sessions", "http://"+listenertest.RefusingAddress(t))
			if tc.endpoint != "" {
				listService(env, "environments", tc.endpoint)
			}
			code, stdout, stderr := invoke(env, "--json", "environments", "get", "--uid", "environment-uid-1")
			if code != invocation.ExitUsage || stdout != "" || !strings.Contains(stderr, tc.wantStderr) {
				t.Fatalf("exit %d stdout %q stderr %q, want a usage error naming %q", code, stdout, stderr, tc.wantStderr)
			}
		})
	}
}

const (
	testHarnessStoreUID = "00000000-0000-4000-8000-00000000000a"
	testWorkspaceUID    = "00000000-0000-4000-8000-00000000000b"
)

func (f *environmentFixture) CreateEnvironment(_ context.Context, r *environmentpb.CreateEnvironmentRequest) (*environmentpb.CreateEnvironmentResponse, error) {
	if r.ActingIdentityUid != "owner" || r.GetSpec().GetHarnessStoreUid() != testHarnessStoreUID || r.GetSpec().GetWorkspace().GetVolumeUid() != testWorkspaceUID || r.GetSpec().GetKubernetesVm() == nil {
		return nil, status.Error(codes.InvalidArgument, "wrong attachment request")
	}
	return &environmentpb.CreateEnvironmentResponse{Name: r.Name, Uid: "new"}, nil
}

func createRequest(workspaceUID string) string {
	return `{"name":"box","actingIdentityUid":"owner","spec":{"harnessStoreUid":"` + testHarnessStoreUID +
		`","workspace":{"volumeUid":"` + workspaceUID + `"},"kubernetesVm":{}}}`
}

func TestCreateFromSpec(t *testing.T) {
	code, out, stderr := invoke(environmentVars(environmentEndpoint(t, &environmentFixture{})), "rpc", "environments", "CreateEnvironment", createRequest(testWorkspaceUID))
	if code != 0 || !strings.Contains(out, `"new"`) {
		t.Fatalf("%d: %s %s", code, out, stderr)
	}
}

func TestRPCChecksProtovalidateRulesBeforeCalling(t *testing.T) {
	fixture := &environmentFixture{}
	code, _, stderr := invoke(environmentVars(environmentEndpoint(t, fixture)), "rpc", "environments", "CreateEnvironment", createRequest("not-a-uuid"))
	if code != invocation.ExitUsage || len(fixture.requests) != 0 {
		t.Fatalf("%d, %d calls: %s", code, len(fixture.requests), stderr)
	}
}

func (f *environmentFixture) ListStoragePools(context.Context, *environmentpb.ListStoragePoolsRequest) (*environmentpb.ListStoragePoolsResponse, error) {
	return &environmentpb.ListStoragePoolsResponse{Pools: []*environmentpb.StoragePool{{Name: "builds"}}}, nil
}

func (f *environmentFixture) GetStoragePool(_ context.Context, r *environmentpb.GetStoragePoolRequest) (*environmentpb.GetStoragePoolResponse, error) {
	if r.GetCreateIdempotencyKey() != "" {
		return nil, status.Error(codes.PermissionDenied, "keyed recovery")
	}
	return &environmentpb.GetStoragePoolResponse{Pool: &environmentpb.StoragePool{Name: r.Name}}, nil
}

func TestStoragePoolInventoryViaRPC(t *testing.T) {
	env := environmentVars(environmentEndpoint(t, &environmentFixture{}))
	for method, request := range map[string]string{"ListStoragePools": "{}", "GetStoragePool": `{"name":"builds"}`} {
		code, out, stderr := invoke(env, "rpc", "environments", method, request)
		if code != 0 || !strings.Contains(out, `"builds"`) {
			t.Fatalf("%s: %d: %s %s", method, code, out, stderr)
		}
	}
}

func TestVolumeRejectsMixedCredentials(t *testing.T) {
	env := environmentVars("https://example.invalid")
	env["AGENTPLANE_ENVIRONMENTS_CERT_FILE"] = "/unused"
	code, _, stderr := invoke(env, "rpc", "environments", "ListVolumes", "{}")
	if code == 0 || !strings.Contains(stderr, "no bearer credential") {
		t.Fatalf("%d %s", code, stderr)
	}
}

func TestExactEnvironmentReadUsesUIDWithoutNeedingLabels(t *testing.T) {
	actor := "acting-uid"
	for _, uid := range []string{"original", "replacement", ""} {
		fixture := &environmentFixture{descriptor: &environmentpb.EnvironmentDescriptor{Uid: uid, IdentityUid: &actor}}
		env := environmentVars(environmentEndpoint(t, fixture))
		code, out, stderr := invoke(env, "environments", "get", "--uid", "original")
		if uid == "original" {
			if code != 0 || !strings.HasPrefix(out, "uid=original ") || !strings.Contains(out, "identity_uid=acting-uid") {
				t.Fatalf("UID-only descriptor: %d, %q, %q", code, out, stderr)
			}
		} else if code == 0 || out != "" {
			t.Fatalf("accepted descriptor with UID %q: %d, %q", uid, code, out)
		}
		onlyRequest[*environmentpb.GetEnvironmentRequest](t, &fixture.unaryLog)
	}
}

func TestDiscoveryChecksTheReturnedName(t *testing.T) {
	fixture := &environmentFixture{}
	code, out, _ := invoke(environmentVars(environmentEndpoint(t, fixture)), "environments", "get", "another-name")
	if code == 0 || out != "" {
		t.Fatalf("accepted different Environment: %d, %q", code, out)
	}
	onlyRequest[*environmentpb.GetEnvironmentByNameRequest](t, &fixture.unaryLog)
}
