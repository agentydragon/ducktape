package mcpserver

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
)

// golden.json is the fixed Go contract fixture for MCP tool calls and direct-tool listings.
//
//go:embed golden.json
var goldenJSON []byte

type goldenVectors struct {
	Server struct {
		Name string `json:"name"`
	} `json:"server"`
	Catalog        json.RawMessage `json:"catalog"`
	DirectListings []goldenListing `json:"direct_listings"`
	Calls          []goldenCall    `json:"calls"`
}

// goldenListing is the direct tools the caller receives, after the generic tools.
type goldenListing struct {
	MaxWaitSeconds    float64           `json:"max_wait_seconds"`
	DirectWaitSeconds float64           `json:"direct_wait_seconds"`
	Core              []goldenExchange  `json:"core"`
	Tools             []json.RawMessage `json:"tools"`
}

type goldenCall struct {
	Name              string           `json:"name"`
	Tool              string           `json:"tool"`
	Arguments         json.RawMessage  `json:"arguments"`
	MaxWaitSeconds    float64          `json:"max_wait_seconds"`
	DirectWaitSeconds float64          `json:"direct_wait_seconds"`
	Core              []goldenExchange `json:"core"`
	Result            json.RawMessage  `json:"result"`
	Reflected         bool             `json:"reflected"`
}

// freshDirectKey is how a vector names a direct call's idempotency key, a fresh `direct-` UUID each call.
const freshDirectKey = "direct-<uuid4>"

// goldenExchange is one core RPC a call makes: its request, and its response or the status it fails with.
type goldenExchange struct {
	RPC      string          `json:"rpc"`
	Request  json.RawMessage `json:"request"`
	Response json.RawMessage `json:"response"`
	Code     string          `json:"code"`
	Message  string          `json:"message"`
}

func (v goldenVectors) catalog(t *testing.T) *pb.ListActionGroupsResponse {
	t.Helper()
	catalog := &pb.ListActionGroupsResponse{}
	if err := protojson.Unmarshal(v.Catalog, catalog); err != nil {
		t.Fatal(err)
	}
	return catalog
}

var rpcMessages = map[string]struct{ request, response func() proto.Message }{
	"SubmitActionRequest": {
		func() proto.Message { return &pb.SubmitActionRequestRequest{} },
		func() proto.Message { return &pb.SubmitActionRequestResponse{} },
	},
	"QueryActionRequests": {
		func() proto.Message { return &pb.QueryActionRequestsRequest{} },
		func() proto.Message { return &pb.QueryActionRequestsResponse{} },
	},
	"GetActionRequest": {
		func() proto.Message { return &pb.GetActionRequestRequest{} },
		func() proto.Message { return &pb.GetActionRequestResponse{} },
	},
	"CancelActionRequest": {
		func() proto.Message { return &pb.CancelActionRequestRequest{} },
		func() proto.Message { return &pb.CancelActionRequestResponse{} },
	},
	"ListActionRequestEvents": {
		func() proto.Message { return &pb.ListActionRequestEventsRequest{} },
		func() proto.Message { return &pb.ListActionRequestEventsResponse{} },
	},
	"GetActionPolicy": {
		func() proto.Message { return &pb.GetActionPolicyRequest{} },
		func() proto.Message { return &pb.GetActionPolicyResponse{} },
	},
}

// catalogAction answers GetAction from the catalog as the core would.
func catalogAction(catalog *pb.ListActionGroupsResponse, request *pb.GetActionRequest) (proto.Message, error) {
	for _, group := range catalog.GetActionGroups() {
		if group.GetKey() != request.GetGroupKey() {
			continue
		}
		if !group.GetAvailable() {
			return nil, status.Error(codes.Unavailable, "test group unavailable")
		}
		for _, action := range group.GetActions() {
			if action.GetName() == request.GetActionKey() {
				return &pb.GetActionResponse{Action: action}, nil
			}
		}
	}
	return nil, status.Error(codes.NotFound, "test unknown Action")
}

// scriptedCore answers the catalog reads from catalog and expects exactly the script's other RPCs, in order. It
// reports how many of them arrived.
func scriptedCore(t *testing.T, catalog *pb.ListActionGroupsResponse, script []goldenExchange) (*fakeCore, func() int) {
	var mu sync.Mutex
	arrived := 0
	core := &fakeCore{
		unary: func(_ context.Context, rpc string, request proto.Message) (proto.Message, error) {
			switch rpc {
			case "ListActionGroups":
				return catalog, nil
			case "GetAction":
				return catalogAction(catalog, request.(*pb.GetActionRequest))
			}
			mu.Lock()
			defer mu.Unlock()
			if arrived == len(script) || script[arrived].RPC != rpc {
				t.Errorf("unexpected %s(%v) after %d of the script's RPCs", rpc, request, arrived)
				return nil, status.Error(codes.Internal, "test script ran out")
			}
			exchange := script[arrived]
			arrived++
			messages := rpcMessages[rpc]
			want := messages.request()
			if err := protojson.Unmarshal(exchange.Request, want); err != nil {
				t.Fatal(err)
			}
			if submitted, ok := request.(*pb.SubmitActionRequestRequest); ok &&
				want.(*pb.SubmitActionRequestRequest).GetIdempotencyKey() == freshDirectKey {
				fresh, found := strings.CutPrefix(submitted.GetIdempotencyKey(), "direct-")
				if id, err := uuid.Parse(fresh); !found || err != nil || id.Version() != 4 {
					t.Errorf("direct call key = %q, want direct- and a random UUID", submitted.GetIdempotencyKey())
				}
				submitted = proto.CloneOf(submitted)
				submitted.IdempotencyKey = freshDirectKey
				request = submitted
			}
			if !proto.Equal(request, want) {
				t.Errorf("%s request = %v, want %v", rpc, request, want)
			}
			if exchange.Code != "" {
				var code codes.Code
				if err := code.UnmarshalJSON([]byte(strconv.Quote(exchange.Code))); err != nil {
					t.Fatal(err)
				}
				return nil, status.Error(code, exchange.Message)
			}
			response := messages.response()
			if err := protojson.Unmarshal(exchange.Response, response); err != nil {
				t.Fatal(err)
			}
			return response, nil
		},
		watch: func(*pb.WatchActionRequestRequest, grpc.ServerStreamingServer[pb.WatchActionRequestResponse]) error {
			t.Error("unexpected watch")
			return status.Error(codes.Internal, "test script has no watch")
		},
	}
	return core, func() int {
		mu.Lock()
		defer mu.Unlock()
		return arrived
	}
}

// decoded is a value as its JSON reads.
func decoded(t *testing.T, value any) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return jsonassert.Decode[map[string]any](t, encoded)
}

// answerValue is the tool's payload apart from SDK framing: resultType is the SDK's result variant and server info
// metadata is added by the protocol transport. The tool content, structured content, and error bit stay asserted.
func answerValue(t *testing.T, answer any) map[string]any {
	t.Helper()
	fields := decoded(t, answer)
	delete(fields, "resultType")
	if meta, ok := fields["_meta"].(map[string]any); ok {
		delete(meta, mcp.MetaKeyServerInfo)
		if len(meta) == 0 {
			delete(fields, "_meta")
		}
	}
	// The MCP result contract treats an omitted isError as false, matching Go's omitempty JSON representation.
	if _, ok := fields["isError"]; !ok {
		fields["isError"] = false
	}
	content, _ := fields["content"].([]any)
	for _, block := range content {
		if block, ok := block.(map[string]any); ok && block["type"] == "text" {
			block["text"] = textValue(block["text"].(string))
		}
	}
	return fields
}

// textValue keeps prose exact and compares a JSON document or embedded JSON as the values it encodes.
func textValue(text string) any {
	if json.Valid([]byte(text)) {
		return json.RawMessage(text)
	}
	var words strings.Builder
	quoted := []any{}
	for i := 0; i < len(text); i++ {
		if i > 0 && text[i-1] == ' ' && (text[i] == '{' || text[i] == '[') {
			var value json.RawMessage
			decoder := json.NewDecoder(strings.NewReader(text[i:]))
			if decoder.Decode(&value) == nil {
				quoted = append(quoted, value)
				words.WriteString("<json>")
				i += int(decoder.InputOffset()) - 1
				continue
			}
		}
		words.WriteByte(text[i])
	}
	return []any{words.String(), quoted}
}

func TestToolTextKeepsExactJSONNumbers(t *testing.T) {
	const id = 9007199254740993
	jsonassert.SameMarshaledValue(t, "entire value", textValue("9007199254740993"), uint64(id))
	jsonassert.SameMarshaledValue(t, "embedded value", textValue(`read {"id":9007199254740993} next`),
		[]any{"read <json> next", []map[string]uint64{{"id": id}}})
}

func TestToolCallsMatchTheGoMCPContract(t *testing.T) {
	vectors := jsonassert.Decode[goldenVectors](t, goldenJSON)
	catalog := vectors.catalog(t)
	for _, vector := range vectors.Calls {
		t.Run(vector.Name, func(t *testing.T) {
			core, arrived := scriptedCore(t, catalog, vector.Core)
			serve := newHarness
			if vector.Reflected {
				serve = newReflectedActionHarness
			}
			session := serve(t, core, Options{
				MaxWaitSeconds:    vector.MaxWaitSeconds,
				DirectWaitSeconds: vector.DirectWaitSeconds,
			}).connect(t, callerToken)
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: vector.Tool, Arguments: vector.Arguments})
			if err != nil {
				t.Fatal(err)
			}
			if arrived() != len(vector.Core) {
				t.Errorf("%d of the script's %d RPCs arrived", arrived(), len(vector.Core))
			}
			if !vector.Reflected {
				jsonassert.SameMarshaledValue(t, "answer", answerValue(t, result), answerValue(t, vector.Result))
				return
			}
			exchange := vector.Core[0]
			if exchange.Code != "" {
				if !result.IsError {
					t.Fatal("reflected RPC refusal was not returned as a tool error")
				}
				return
			}
			if result.IsError {
				t.Fatalf("reflected RPC returned error: %v", result.Content)
			}
			want := rpcMessages[exchange.RPC].response()
			if err := protojson.Unmarshal(exchange.Response, want); err != nil {
				t.Fatal(err)
			}
			raw, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			jsonassert.SameMarshaledValue(t, "structured ProtoJSON", result.StructuredContent, json.RawMessage(raw))
			jsonassert.SameMarshaledValue(t, "text ProtoJSON", json.RawMessage(text(t, result)), json.RawMessage(raw))
		})
	}
}

func TestToolsAreListedAccordingToTheGoMCPContract(t *testing.T) {
	vectors := jsonassert.Decode[goldenVectors](t, goldenJSON)
	catalog := vectors.catalog(t)
	generic := jsonassert.Decode[[]map[string]any](t, toolsJSON)
	for _, listing := range vectors.DirectListings {
		t.Run(fmt.Sprintf("direct wait %vs", listing.DirectWaitSeconds), func(t *testing.T) {
			core, arrived := scriptedCore(t, catalog, listing.Core)
			session := newHarness(t, core, Options{
				MaxWaitSeconds:    listing.MaxWaitSeconds,
				DirectWaitSeconds: listing.DirectWaitSeconds,
			}).connect(t, callerToken)
			if got := session.InitializeResult().ServerInfo.Name; got != vectors.Server.Name {
				t.Errorf("server name = %q, want %q", got, vectors.Server.Name)
			}
			listed, err := session.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if arrived() != len(listing.Core) {
				t.Errorf("%d of the script's %d RPCs arrived", arrived(), len(listing.Core))
			}
			// The SDK sorts generic tools by name and the Go server appends direct tools in group/name order.
			want := map[string]any{}
			for _, definition := range generic {
				want[definition["name"].(string)] = toolValue(t, definition)
			}
			got, gotDirect := map[string]any{}, []*mcp.Tool{}
			for _, tool := range listed.Tools {
				if tool.Name == waitForActionName {
					continue // The standalone wait tool has its own contract tests.
				}
				if strings.Contains(tool.Name, directSeparator) {
					gotDirect = append(gotDirect, tool)
				} else {
					got[tool.Name] = tool
				}
			}
			jsonassert.SameMarshaledValue(t, "generic tools", got, want)
			jsonassert.SameMarshaledValue(t, "direct tools", gotDirect, listing.Tools)
		})
	}
}

// toolValue reads static definitions through the SDK type so the expected wire form includes its false hint defaults.
func toolValue(t *testing.T, tool map[string]any) map[string]any {
	t.Helper()
	fields := maps.Clone(tool)
	if hints, ok := fields["annotations"]; ok {
		encoded, err := json.Marshal(hints)
		if err != nil {
			t.Fatal(err)
		}
		var parsed mcp.ToolAnnotations
		if err := json.Unmarshal(encoded, &parsed); err != nil {
			t.Fatal(err)
		}
		fields["annotations"] = parsed
	}
	return fields
}
