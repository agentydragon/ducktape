package mcpserver

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func waitReply(t *testing.T, result *mcp.CallToolResult) *pb.ActionRequest {
	t.Helper()
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var reply map[string]json.RawMessage
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply) != 1 || reply["action_request"] == nil {
		t.Fatalf("structuredContent fields = %v, want only action_request", reply)
	}
	receipt := new(pb.ActionRequest)
	if err := protojson.Unmarshal(reply["action_request"], receipt); err != nil {
		t.Fatalf("wait returned no receipt: %v", err)
	}
	return receipt
}

func TestWaitForActionReadsByKeyAndRelaysNativeResult(t *testing.T) {
	receipt := answeredRequest(t)
	stored, err := structpb.NewValue(map[string]any{
		"content":           []any{map[string]any{"type": "image", "mimeType": "image/png", "data": "AQID"}},
		"structuredContent": map[string]any{"answer": 42},
		"isError":           true,
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt.Execution.Result = stored
	recorder := &recordingCore{}
	session := newHarness(t, recorder.core(map[string]proto.Message{
		"ListActionGroups":    testCatalog,
		"QueryActionRequests": &pb.QueryActionRequestsResponse{ActionRequests: []*pb.ActionRequest{{Id: receipt.GetId()}}},
		"GetActionRequest":    &pb.GetActionRequestResponse{ActionRequest: receipt},
	}, noWatch), Options{MaxWaitSeconds: 2}).connect(t, callerToken)
	result := callTool(t, session, waitForActionName, `{"idempotency_key":"test-key","wait_seconds":0}`)
	got := waitReply(t, result)
	if !proto.Equal(got, receipt) || !result.IsError {
		t.Errorf("got receipt %v, is_error %t", got, result.IsError)
	}
	if len(result.Content) == 0 {
		t.Fatal("no native content blocks")
	}
	picture, ok := result.Content[0].(*mcp.ImageContent)
	if !ok || picture.MIMEType != "image/png" || !bytes.Equal(picture.Data, []byte{1, 2, 3}) {
		t.Errorf("first block = %#v, want the native image", result.Content[0])
	}
	if calls, _ := withoutCatalogRPC(recorder.recorded()); !slices.Equal(calls, []string{"QueryActionRequests", "GetActionRequest"}) {
		t.Errorf("RPCs = %v, want one key lookup and one receipt read", calls)
	}
}

func TestWaitForActionUsesTheLatestReceiptOnTimeout(t *testing.T) {
	running := testRequest(pb.ActionState_ACTION_STATE_RUNNING)
	recorder := &recordingCore{}
	session := newHarness(t, recorder.core(nil, sendThenFail(codes.DeadlineExceeded,
		testRequest(pb.ActionState_ACTION_STATE_ALLOWED), running,
	)), Options{MaxWaitSeconds: 3}).connect(t, callerToken)
	result := callTool(t, session, waitForActionName, `{"request_id":"`+testRequestID+`","wait_seconds":2}`)
	got := waitReply(t, result)
	if result.IsError || !proto.Equal(got, running) {
		t.Errorf("got receipt %v, is_error %t", got, result.IsError)
	}
	if calls, _ := withoutCatalogRPC(recorder.recorded()); !slices.Equal(calls, []string{"WatchActionRequest"}) {
		t.Errorf("RPCs = %v, want one watch", calls)
	}
}

func TestWaitForActionRefusesInvalidSelectorsAndWaitsBeforeCallingCore(t *testing.T) {
	recorder := &recordingCore{}
	session := newHarness(t, recorder.core(nil, noWatch), Options{MaxWaitSeconds: 2}).connect(t, callerToken)
	for name, arguments := range map[string]string{
		"no selector":   `{}`,
		"two selectors": `{"request_id":"` + testRequestID + `","idempotency_key":"test-key"}`,
		"over the cap":  `{"idempotency_key":"test-key","wait_seconds":3}`,
		"legacy until":  `{"idempotency_key":"test-key","until":"decision"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if result := callTool(t, session, waitForActionName, arguments); !result.IsError {
				t.Fatalf("wait accepted invalid input %s", arguments)
			}
		})
	}
	if calls, _ := withoutCatalogRPC(recorder.recorded()); len(calls) != 0 {
		t.Errorf("invalid inputs reached the core: %v", calls)
	}
}
