package cli

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
)

func resultValue(t *testing.T, value string) *structpb.Value {
	t.Helper()
	parsed := &structpb.Value{}
	if err := protojson.Unmarshal([]byte(value), parsed); err != nil {
		t.Fatal(err)
	}
	return parsed
}

func requestWithResult(t *testing.T, value string) *action_servicepb.ActionRequest {
	t.Helper()
	request := testActionRequest(waitedID, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	request.Execution = &action_servicepb.Execution{Result: resultValue(t, value)}
	return request
}

func TestSucceededActionExitsZeroWhateverItsResultSays(t *testing.T) {
	results := map[string]string{
		"a script that exited 3": `{"exit":{"exit_code":3},"stdout":"","stderr":"boom"}`,
		"an MCP tool error":      `{"content":[{"type":"text","text":"it broke"}],"isError":true}`,
		"no result":              `null`,
	}
	for name, value := range results {
		t.Run(name, func(t *testing.T) {
			fake, endpoint := newActionFake(t)
			fake.getRequest = func(context.Context, *action_servicepb.GetActionRequestRequest) (*action_servicepb.GetActionRequestResponse, error) {
				return &action_servicepb.GetActionRequestResponse{ActionRequest: requestWithResult(t, value)}, nil
			}
			code, stdout, _ := invoke(actionsEnv(endpoint), "actions", "wait", waitedID)
			if code != 0 {
				t.Errorf("exit %d, stdout %q; want success", code, stdout)
			}
			assertResponse(t, stdout, &action_servicepb.GetActionRequestResponse{ActionRequest: requestWithResult(t, value)})
		})
	}
}

func TestCancelExitsByOutcome(t *testing.T) {
	cases := []struct {
		outcome  action_servicepb.CancellationOutcome
		wantExit int
	}{
		{action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_CANCELLED, 0},
		{action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_ALREADY_CANCELLED, 0},
		{action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_TOO_LATE, invocation.ExitTooLate},
		{action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_ALREADY_FINISHED, invocation.ExitAlreadyFinished},
	}
	for _, tc := range cases {
		fake, endpoint := newActionFake(t)
		fake.cancelRequest = func(_ context.Context, request *action_servicepb.CancelActionRequestRequest) (*action_servicepb.CancelActionRequestResponse, error) {
			return &action_servicepb.CancelActionRequestResponse{
				Outcome:       tc.outcome,
				ActionRequest: testActionRequest(request.GetRequestId(), action_servicepb.ActionState_ACTION_STATE_CANCELLED),
			}, nil
		}
		code, stdout, _ := invoke(actionsEnv(endpoint), "actions", "cancel", waitedID)
		got := decodeObject(t, stdout)
		if code != tc.wantExit || got["outcome"] != tc.outcome.String() || got["actionRequest"] == nil || fake.count("CancelActionRequest") != 1 {
			t.Errorf("%s: exit %d, stdout %q; want exit %d and the generated response", tc.outcome, code, stdout, tc.wantExit)
		}
	}
}

func TestCancelOfAnUnknownRequestExitsNotFound(t *testing.T) {
	fake, endpoint := newActionFake(t)
	fake.cancelRequest = func(context.Context, *action_servicepb.CancelActionRequestRequest) (*action_servicepb.CancelActionRequestResponse, error) {
		return nil, status.Error(codes.NotFound, "Action request not found")
	}
	if code, stdout, _ := invoke(actionsEnv(endpoint), "actions", "cancel", missingID); code != invocation.ExitNotFound || stdout != "" {
		t.Errorf("exit %d, stdout %q; want exit 5", code, stdout)
	}
}

func TestJSONOutputIsGeneratedProtoJSON(t *testing.T) {
	fake, endpoint := newActionFake(t)
	next := "next-request"
	fake.queryRequests = func(context.Context, *action_servicepb.QueryActionRequestsRequest) (*action_servicepb.QueryActionRequestsResponse, error) {
		return &action_servicepb.QueryActionRequestsResponse{ActionRequests: []*action_servicepb.ActionRequest{
			receiptAt("test-request-one", action_servicepb.ActionState_ACTION_STATE_SUCCEEDED),
			receiptAt("test-request-two", action_servicepb.ActionState_ACTION_STATE_FAILED),
		}, NextCursor: &next}, nil
	}
	code, stdout, _ := invoke(actionsEnv(endpoint), "rpc", "actions", "QueryActionRequests", "{}")
	if code != 0 {
		t.Fatalf("exit %d: %q", code, stdout)
	}
	want, _ := fake.queryRequests(context.Background(), nil)
	assertResponse(t, stdout, want)
}

func TestActionsSendTheConfiguredBearerAsMetadata(t *testing.T) {
	fake, endpoint := newActionFake(t)
	_, _, _ = invoke(actionsEnv(endpoint), "actions", "wait", waitedID)
	calls := fake.callLog()
	if len(calls) != 1 || !slices.Equal(calls[0].authorization, []string{"Bearer " + testCredential}) {
		t.Errorf("calls %+v; want the credential as Authorization metadata", calls)
	}
}

func TestActionBaseURLRejectsAPathBeforeCallingTheService(t *testing.T) {
	fake, endpoint := newActionFake(t)
	env := actionsEnv(endpoint + "/prefix")
	code, stdout, stderr := invoke(env, "actions", "wait", waitedID)
	if code != invocation.ExitUsage || stdout != "" || len(fake.callLog()) != 0 || !strings.Contains(stderr, "must not include a path") {
		t.Errorf("exit %d, stdout %q, stderr %q, calls %+v", code, stdout, stderr, fake.callLog())
	}
}

func TestShowAndPolicyUseGeneratedCalls(t *testing.T) {
	fake, endpoint := newActionFake(t)
	fake.getAction = func(_ context.Context, request *action_servicepb.GetActionRequest) (*action_servicepb.GetActionResponse, error) {
		return &action_servicepb.GetActionResponse{Action: &action_servicepb.Action{
			Group: request.GetGroupKey(), Name: request.GetActionKey(), Description: "test description",
			InputSchema: &structpb.Struct{Fields: map[string]*structpb.Value{}},
		}}, nil
	}
	invoke(actionsEnv(endpoint), "rpc", "actions", "GetAction", `{"groupKey":"test-group","actionKey":"test-action"}`)
	invoke(actionsEnv(endpoint), "rpc", "actions", "GetActionPolicy", "{}")
	calls := fake.callLog()
	if len(calls) != 2 || calls[0].method != "GetAction" || calls[1].method != "GetActionPolicy" {
		t.Errorf("calls %+v; want GetAction and GetActionPolicy", calls)
	}
}
