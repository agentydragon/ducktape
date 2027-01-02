package mcpserver

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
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
	if len(result.Content) == 0 {
		t.Fatal("wait returned no content blocks")
	}
	last := result.Content[len(result.Content)-1]
	block, ok := last.(*mcp.TextContent)
	if !ok {
		t.Fatalf("last block = %T, want receipt text", last)
	}
	receipt := decodeWaitReceipt(t, []byte(block.Text))
	if result.StructuredContent != nil {
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if structured := decodeWaitReceipt(t, raw); !proto.Equal(structured, receipt) {
			t.Fatalf("structuredContent receipt %v differs from text receipt %v", structured, receipt)
		}
	}
	return receipt
}

func decodeWaitReceipt(t *testing.T, raw []byte) *pb.ActionRequest {
	t.Helper()
	var reply map[string]json.RawMessage
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply) != 1 || reply["action_request"] == nil {
		t.Fatalf("wait reply fields = %v, want only action_request", reply)
	}
	receipt := new(pb.ActionRequest)
	if err := protojson.Unmarshal(reply["action_request"], receipt); err != nil {
		t.Fatalf("wait returned no receipt: %v", err)
	}
	return receipt
}

func TestWaitForActionReadsByKeyAndRelaysNativeResult(t *testing.T) {
	for _, tc := range []struct {
		name    string
		isError bool
	}{{"success", false}, {"backend error", true}} {
		t.Run(tc.name, func(t *testing.T) {
			const imageBase64 = "AQID"
			receipt := answeredRequest(t)
			stored, err := structpb.NewValue(map[string]any{
				"content": []any{
					map[string]any{"type": "text", "text": "native result text"},
					map[string]any{"type": "image", "mimeType": "image/png", "data": imageBase64},
				},
				"structuredContent": map[string]any{"answer": 42},
				"isError":           tc.isError,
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
			if result.StructuredContent != nil || result.IsError != tc.isError {
				t.Errorf("structuredContent = %v, isError = %t; want no structuredContent and isError = %t",
					result.StructuredContent, result.IsError, tc.isError)
			}
			if len(result.Content) != 3 {
				t.Fatalf("got %d blocks, want native text, native image, and receipt text", len(result.Content))
			}
			if block, ok := result.Content[0].(*mcp.TextContent); !ok || block.Text != "native result text" {
				t.Errorf("first block = %#v, want the native text", result.Content[0])
			}
			if block, ok := result.Content[1].(*mcp.ImageContent); !ok || block.MIMEType != "image/png" || !bytes.Equal(block.Data, []byte{1, 2, 3}) {
				t.Errorf("second block = %#v, want the native image", result.Content[1])
			}
			last, ok := result.Content[2].(*mcp.TextContent)
			if !ok || strings.Contains(last.Text, imageBase64) {
				t.Fatalf("last block = %#v, want receipt text without image base64", result.Content[2])
			}
			got := waitReply(t, result)
			want := proto.CloneOf(receipt)
			want.Execution.Result = nil
			if !proto.Equal(got, want) {
				t.Errorf("got receipt %v, want %v", got, want)
			}
			if calls, _ := withoutCatalogRPC(recorder.recorded()); !slices.Equal(calls, []string{"QueryActionRequests", "GetActionRequest"}) {
				t.Errorf("RPCs = %v, want one key lookup and one receipt read", calls)
			}
		})
	}
}

func TestWaitForActionReturnsFullReceiptForStructuredOnlyResult(t *testing.T) {
	receipt := answeredRequest(t)
	stored, err := structpb.NewValue(map[string]any{"structuredContent": map[string]any{"answer": 42}})
	if err != nil {
		t.Fatal(err)
	}
	receipt.Execution.Result = stored
	session := newHarness(t, (&recordingCore{}).core(map[string]proto.Message{
		"ListActionGroups": testCatalog,
		"GetActionRequest": &pb.GetActionRequestResponse{ActionRequest: receipt},
	}, noWatch), Options{MaxWaitSeconds: 2}).connect(t, callerToken)

	result := callTool(t, session, waitForActionName, `{"request_id":"`+receipt.GetId()+`"}`)
	if result.StructuredContent == nil || len(result.Content) != 1 {
		t.Fatalf("wait result = %v, want structuredContent and one text block", result)
	}
	if got := waitReply(t, result); !proto.Equal(got, receipt) || result.IsError {
		t.Errorf("got receipt %v and isError = %t, want the full receipt and no tool error", got, result.IsError)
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
