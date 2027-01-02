package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"

	"github.com/agentydragon/ducktape/agentplane/action_service/client/directtools"
	"github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/reflection"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
)

// directCatalog offers test-mcp/alpha as a direct tool; test-mcp/internal is an Action that is not one.
var directCatalog = &pb.ListActionGroupsResponse{ActionGroups: []*pb.ActionGroup{{
	Key:          "test-mcp",
	Title:        "Test MCP",
	ExecutorKind: pb.ExecutorKind_EXECUTOR_KIND_MCP,
	Available:    true,
	Actions: []*pb.Action{
		{Group: "test-mcp", Name: "alpha", Description: "test-alpha"},
		{Group: "test-mcp", Name: "internal", Description: "test-internal"},
	},
	DirectTools: []string{"alpha"},
}}}

func TestDirectCallReturnsRecoveryHandleAfterWrite(t *testing.T) {
	for _, lostReply := range []bool{true, false} {
		t.Run(fmt.Sprintf("lostSubmitReply=%t", lostReply), func(t *testing.T) {
			keys := make(chan string, 2)
			core := &fakeCore{
				unary: func(_ context.Context, rpc string, request proto.Message) (proto.Message, error) {
					switch rpc {
					case "ListActionGroups":
						return directCatalog, nil
					case "SubmitActionRequest":
						keys <- request.(*pb.SubmitActionRequestRequest).GetIdempotencyKey()
						if lostReply {
							return nil, status.Error(codes.Unavailable, "lost reply")
						}
						return &pb.SubmitActionRequestResponse{ActionRequest: testRequest(pb.ActionState_ACTION_STATE_ALLOWED)}, nil
					default:
						return nil, status.Error(codes.Unimplemented, rpc)
					}
				},
				watch: func(*pb.WatchActionRequestRequest, grpc.ServerStreamingServer[pb.WatchActionRequestResponse]) error {
					return status.Error(codes.Unavailable, "lost watch")
				},
			}
			session := newHarness(t, core, Options{MaxWaitSeconds: 30, DirectWaitSeconds: 1}).connect(t, callerToken)
			result := callTool(t, session, "test-mcp__alpha", `{}`)
			if len(keys) != 1 {
				t.Fatalf("got %d submissions, want one", len(keys))
			}
			want := fmt.Sprintf("get_action_result(request_id=%q)", testRequestID)
			if lostReply {
				want = fmt.Sprintf("get_action_request(idempotency_key=%q)", <-keys)
			}
			if got := text(t, result); !result.IsError || !strings.Contains(got, want) {
				t.Errorf("got %q, want recovery with %q", got, want)
			}
		})
	}
}

func TestADirectCallAnswersWhenItsActionFinishesOrItsWaitPasses(t *testing.T) {
	running := testRequest(pb.ActionState_ACTION_STATE_RUNNING)
	for _, tc := range []struct {
		name   string
		frames []*pb.ActionRequest
		// finished ends the watch after its frames; otherwise the watch stays open past the direct wait.
		finished bool
		want     string
	}{
		{"finished within the wait", []*pb.ActionRequest{running, answeredRequest(t)}, true, "test answer"},
		{"still running after the wait", []*pb.ActionRequest{running}, false, "Action request " + testRequestID +
			` was approved and has not finished (running). This is not its result: call get_action_result(request_id="` +
			testRequestID + `", wait={"wait_seconds": 30}) to keep waiting.`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var watched []*pb.WatchActionRequestRequest
			var remaining []time.Duration
			recorder := &recordingCore{}
			session := newHarness(t, recorder.core(map[string]proto.Message{
				"ListActionGroups": directCatalog,
				"SubmitActionRequest": &pb.SubmitActionRequestResponse{
					ActionRequest: testRequest(pb.ActionState_ACTION_STATE_ALLOWED),
				},
			}, func(request *pb.WatchActionRequestRequest, stream grpc.ServerStreamingServer[pb.WatchActionRequestResponse]) error {
				deadline, _ := stream.Context().Deadline()
				mu.Lock()
				watched, remaining = append(watched, request), append(remaining, time.Until(deadline))
				mu.Unlock()
				for _, frame := range tc.frames {
					if err := stream.Send(&pb.WatchActionRequestResponse{ActionRequest: frame}); err != nil {
						return err
					}
				}
				if tc.finished {
					return nil
				}
				<-stream.Context().Done()
				return stream.Context().Err()
			}), Options{MaxWaitSeconds: 30, DirectWaitSeconds: 0.2}).connect(t, callerToken)
			result := callTool(t, session, "test-mcp__alpha", `{}`)
			if got := text(t, result); result.IsError || got != tc.want {
				t.Errorf("answer = %q (error %v), want %q", got, result.IsError, tc.want)
			}
			mu.Lock()
			defer mu.Unlock()
			want := &pb.WatchActionRequestRequest{RequestId: testRequestID, Until: pb.WatchUntil_WATCH_UNTIL_TERMINAL}
			if len(watched) != 1 || !proto.Equal(watched[0], want) || remaining[0] > 200*time.Millisecond {
				t.Errorf("watched %v with %v left, want %v within the direct wait", watched, remaining, want)
			}
			rpcs, callers := recorder.recorded()
			operations, operationCallers := withoutCatalogRPC(rpcs, callers)
			if wantRPCs := []string{"SubmitActionRequest", "WatchActionRequest"}; !slices.Equal(operations, wantRPCs) ||
				slices.ContainsFunc(callers, func(caller string) bool { return caller != "test-caller" }) ||
				slices.ContainsFunc(operationCallers, func(caller string) bool { return caller != "test-caller" }) ||
				len(rpcs)-len(operations) < 2 {
				t.Errorf("core saw %v as %v, want %v as test-caller plus the catalog snapshot and current-action check", rpcs, callers, wantRPCs)
			}
		})
	}
}

func TestANameNoGroupOffersAsADirectToolIsAnUnknownTool(t *testing.T) {
	recorder := &recordingCore{}
	session := newHarness(t, recorder.core(map[string]proto.Message{"ListActionGroups": directCatalog}, noWatch),
		Options{MaxWaitSeconds: 30, DirectWaitSeconds: 30}).connect(t, callerToken)
	for _, name := range []string{"test-mcp__internal", "test-mcp__test-unknown", "test-other__alpha"} {
		t.Run(name, func(t *testing.T) {
			if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{}}); err == nil {
				t.Error("call answered, want an unknown tool error")
			}
		})
	}
	t.Run("arguments that are no object", func(t *testing.T) {
		if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "test-mcp__alpha", Arguments: json.RawMessage(`[1]`)}); err == nil {
			t.Error("call answered, want an invalid params error")
		}
	})
	if rpcs, _ := recorder.recorded(); slices.Contains(rpcs, "SubmitActionRequest") {
		t.Errorf("core saw %v, want no submission", rpcs)
	}
}

func TestDirectToolListingMatchesTheSelectedProfile(t *testing.T) {
	for _, tc := range []struct {
		name              string
		allowedProfileIDs []string
		policyProfileID   *string
		directProfileID   *string
		wantListed        bool
	}{
		{name: "unprofiled rule matches unprofiled Action", wantListed: true},
		{name: "profile rule does not match unprofiled Action", policyProfileID: new("service")},
		{name: "exact profile rule matches sole implicit profile", allowedProfileIDs: []string{"service"}, policyProfileID: new("service"), wantListed: true},
		{name: "unprofiled rule does not match sole implicit profile", allowedProfileIDs: []string{"service"}},
		{name: "multiple profiles have no implicit direct selection", allowedProfileIDs: []string{"caller", "service"}, policyProfileID: new("service")},
		{name: "disallowed pin cannot fall back to the sole profile", allowedProfileIDs: []string{"caller"}, directProfileID: new("service"), policyProfileID: new("caller")},
		{name: "empty pin cannot match unprofiled rule", directProfileID: new("")},
		{name: "empty sole profile cannot match unprofiled rule", allowedProfileIDs: []string{""}},
		{name: "caller tool with caller rule", allowedProfileIDs: []string{"caller", "service"}, directProfileID: new("caller"), policyProfileID: new("caller"), wantListed: true},
		{name: "service rule cannot list caller tool", allowedProfileIDs: []string{"caller", "service"}, directProfileID: new("caller"), policyProfileID: new("service")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := proto.CloneOf(directCatalog)
			catalog.ActionGroups[0].Actions[0].AllowedProfileIds = slices.Clone(tc.allowedProfileIDs)
			catalog.ActionGroups[0].Actions[0].DirectToolProfileId = tc.directProfileID
			approval := &pb.AutoApprovalCandidate{Group: "test-mcp", Name: "alpha", ExecutionProfileId: tc.policyProfileID}
			core := &recordingCore{}
			session := newHarness(t, core.core(map[string]proto.Message{
				"ListActionGroups": catalog,
				"GetActionPolicy":  &pb.GetActionPolicyResponse{ActionPolicy: &pb.CallerActionPolicy{AutoApprovalCandidates: []*pb.AutoApprovalCandidate{approval}}},
			}, noWatch), Options{MaxWaitSeconds: 30}).connect(t, callerToken)
			listed, err := session.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			got := slices.ContainsFunc(listed.Tools, func(tool *mcp.Tool) bool { return tool.Name == "test-mcp__alpha" })
			if got != tc.wantListed {
				t.Errorf("profiled direct tool listed=%t, want %t", got, tc.wantListed)
			}
		})
	}
}

func TestProfileViewExposesOnlyTheCurrentContract(t *testing.T) {
	profile := decoded(t, profileView(&pb.ExecutionProfile{
		Id: "service", Description: "Use the Action Service identity.",
		Mode: pb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE,
	}))
	if len(profile) != 3 || profile["id"] != "service" || profile["mode"] != "action_service" ||
		profile["description"] != "Use the Action Service identity." {
		t.Fatalf("execution profile view = %v, want id, mode, and description only", profile)
	}
}

func TestADirectListingTheCoreFailsStillListsTheGenericTools(t *testing.T) {
	session := newHarness(t, (&recordingCore{}).core(nil, noWatch), Options{MaxWaitSeconds: 30}).connect(t, callerToken)
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var generic []toolDefinition
	if err := json.Unmarshal(toolsJSON, &generic); err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != len(generic)+1 || !slices.ContainsFunc(listed.Tools, func(tool *mcp.Tool) bool {
		return tool.Name == waitForActionName
	}) || slices.ContainsFunc(listed.Tools, func(tool *mcp.Tool) bool {
		return strings.Contains(tool.Name, directSeparator)
	}) {
		t.Errorf("listed %d tools, want the %d legacy tools and %s", len(listed.Tools), len(generic), waitForActionName)
	}
}

func TestInvalidDirectToolMetadataFailsWithASanitizedRetryableResponse(t *testing.T) {
	catalog := proto.CloneOf(directCatalog)
	const schemaSentinel = "private-schema-sentinel"
	schema, err := structpb.NewStruct(map[string]any{"type": "string", "description": schemaSentinel})
	if err != nil {
		t.Fatal(err)
	}
	catalog.ActionGroups[0].Actions[0].InputSchema = schema
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	h := newHarness(t, (&recordingCore{}).core(map[string]proto.Message{"ListActionGroups": catalog}, noWatch), Options{
		MaxWaitSeconds: 30,
		Logger:         logger,
	})
	response := post(t, h.url(), mcpHeaders("Bearer "+callerToken), toolsList)
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") == "" ||
		strings.Contains(string(body), "test-mcp__alpha") || strings.Contains(string(body), "AddTool") || strings.Contains(string(body), schemaSentinel) {
		t.Errorf("answered %d with Retry-After %q and body %q, want sanitized retryable 503",
			response.StatusCode, response.Header.Get("Retry-After"), body)
	}
	if !strings.Contains(logs.String(), "test-mcp__alpha") || !strings.Contains(logs.String(), "SDK rejected direct tool metadata") ||
		strings.Contains(logs.String(), schemaSentinel) {
		t.Errorf("server log %q, want the tool identity and generic metadata error without schema text", logs.String())
	}
}

func TestUnvalidatedDirectToolUsesACompatibleSchema(t *testing.T) {
	group := proto.CloneOf(directCatalog.ActionGroups[0])
	group.Actions[0].InputSchema = &structpb.Struct{Fields: map[string]*structpb.Value{"type": structpb.NewStringValue("invalid")}}
	group.Actions[0].InputSchemaValidation = &pb.InputSchemaValidation{Status: pb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED, Reason: pb.InputSchemaValidationReason_INPUT_SCHEMA_VALIDATION_REASON_SCHEMA_COMPILE_FAILED, Detail: new("Agentplane cannot validate arguments")}
	tool := (&tools{}).directTool(group, group.Actions[0])
	if !strings.Contains(tool.Description, "Agentplane cannot validate arguments") || !strings.Contains(tool.Description, "does not validate arguments") {
		t.Fatalf("description = %q", tool.Description)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	if err := addDirectTool(server, tool, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{}, nil
	}); err != nil {
		t.Fatalf("fallback schema could not be registered: %v", err)
	}
}

func TestDirectToolCatalogIsCompleteThroughTheSDKClient(t *testing.T) {
	group := &pb.ActionGroup{Key: "test-mcp", Title: "Test MCP", Available: true}
	for i := range mcp.DefaultPageSize + 1 {
		name := fmt.Sprintf("item-%04d", i)
		group.DirectTools = append(group.DirectTools, name)
		group.Actions = append(group.Actions, &pb.Action{Group: group.Key, Name: name})
	}
	catalog := &pb.ListActionGroupsResponse{ActionGroups: []*pb.ActionGroup{group}}
	policy := &pb.GetActionPolicyResponse{ActionPolicy: &pb.CallerActionPolicy{}}
	for _, name := range group.DirectTools {
		policy.ActionPolicy.AutoApprovalCandidates = append(policy.ActionPolicy.AutoApprovalCandidates, &pb.AutoApprovalCandidate{Group: group.Key, Name: name})
	}
	recorder := &recordingCore{}
	session := newHarness(t, recorder.core(map[string]proto.Message{
		"ListActionGroups": catalog,
		"GetActionPolicy":  policy,
	}, noWatch), Options{MaxWaitSeconds: 30}).connect(t, callerToken)
	// The handler rebuilds its caller-specific registry for each HTTP request. Use the SDK's iterator to check
	// that this integration preserves the complete catalog when it spans requests.
	var listedDirect []string
	for tool, err := range session.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(tool.Name, directSeparator) {
			listedDirect = append(listedDirect, tool.Name)
		}
	}
	if len(listedDirect) != mcp.DefaultPageSize+1 {
		t.Fatalf("listed %d direct tools, want %d", len(listedDirect), mcp.DefaultPageSize+1)
	}
}

func TestAHiddenDirectToolStillReachesTheCoreDecidedOnlyCheck(t *testing.T) {
	catalog := proto.CloneOf(directCatalog)
	action := catalog.ActionGroups[0].Actions[0]
	action.AllowedProfileIds = []string{"caller", "service"}
	action.DirectToolProfileId = new("caller")
	var submission *pb.SubmitActionRequestRequest
	recorder := &recordingCore{}
	core := &fakeCore{
		unary: func(ctx context.Context, rpc string, request proto.Message) (proto.Message, error) {
			recorder.record(ctx, rpc)
			switch rpc {
			case "ListActionGroups":
				return catalog, nil
			case "GetActionPolicy":
				return &pb.GetActionPolicyResponse{ActionPolicy: &pb.CallerActionPolicy{Synced: true}}, nil
			case "SubmitActionRequest":
				submission = proto.Clone(request).(*pb.SubmitActionRequestRequest)
				return nil, status.Error(codes.PermissionDenied, "no policy approved this Action")
			default:
				return nil, status.Error(codes.Unimplemented, rpc)
			}
		},
		watch: noWatch,
	}
	session := newHarness(t, core, Options{MaxWaitSeconds: 30, DirectWaitSeconds: 30}).connect(t, callerToken)
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(listed.Tools, func(tool *mcp.Tool) bool { return tool.Name == "test-mcp__alpha" }) {
		t.Fatal("unapproved direct tool was listed")
	}
	result := callTool(t, session, "test-mcp__alpha", `{}`)
	if !result.IsError || !strings.Contains(text(t, result), "nothing was submitted") {
		t.Errorf("answer = %q (error %v), want the core's decided-only refusal", text(t, result), result.IsError)
	}
	if submission == nil || !submission.DecidedOnly || submission.GetExecutionProfileId() != "caller" || submission.RequireUnprofiled {
		t.Errorf("core submission = %v, want DecidedOnly true", submission)
	}
}

type readPeer struct {
	pb.UnimplementedActionServiceServer
}

func (readPeer) QueryActionRequests(context.Context, *pb.QueryActionRequestsRequest) (*pb.QueryActionRequestsResponse, error) {
	return &pb.QueryActionRequestsResponse{}, nil
}

type writePeer struct {
	threadspb.UnimplementedThreadServiceServer
	calls atomic.Int32
}

func (p *writePeer) PostThreadMessage(context.Context, *threadspb.PostThreadMessageRequest) (*threadspb.PostThreadMessageResponse, error) {
	p.calls.Add(1)
	return nil, status.Error(codes.PermissionDenied, "not a participant")
}

type guidePeer struct {
	docspb.UnimplementedDocsServiceServer
}

func (guidePeer) GetGuide(_ context.Context, req *docspb.GetGuideRequest) (*docspb.GetGuideResponse, error) {
	return &docspb.GetGuideResponse{Path: req.GetPath(), Markdown: "# Example guide"}, nil
}

func TestReflectedToolsDuringCatalogOutage(t *testing.T) {
	server := grpc.NewServer()
	docspb.RegisterDocsServiceServer(server, guidePeer{})
	pb.RegisterActionServiceServer(server, readPeer{})
	writer := new(writePeer)
	threadspb.RegisterThreadServiceServer(server, writer)
	reflection.Register(server)
	target := grpcserver.Serve(t, server)
	peer := func(group, title, service string) *peertlsconfig.ToolPeer {
		return &peertlsconfig.ToolPeer{
			Group: &group, Title: &title, Service: &service, Target: &target,
			RefreshInterval: durationpb.New(time.Minute), RefreshTimeout: durationpb.New(10 * time.Second), RequestTimeout: durationpb.New(30 * time.Second),
		}
	}
	hosts, err := directtools.Open(t.Context(), []*peertlsconfig.ToolPeer{
		peer("actions", "Test actions", pb.ActionService_ServiceDesc.ServiceName),
		peer("test_docs", "Test guides", docspb.DocsService_ServiceDesc.ServiceName),
		peer("threads", "Test threads", threadspb.ThreadService_ServiceDesc.ServiceName),
	}, func(string) (credentials.TransportCredentials, error) { return insecure.NewCredentials(), nil })
	if err != nil {
		t.Fatal(err)
	}
	defer hosts.Close()
	var calls atomic.Int32
	core := &fakeCore{unary: func(context.Context, string, proto.Message) (proto.Message, error) {
		calls.Add(1)
		return nil, status.Error(codes.Unavailable, "catalog offline")
	}}
	session := newHarness(t, core, Options{MaxWaitSeconds: 30, Reflected: hosts, ToolContext: func(ctx context.Context) (context.Context, error) { return ctx, nil }}).connect(t, callerToken)
	deadline := time.Now().Add(10 * time.Second)
	for len(hosts.Bindings()) < 7 || !slices.ContainsFunc(hosts.Bindings(), func(b *directtools.Binding) bool {
		return b.Name == "GetGuide"
	}) {
		if time.Now().After(deadline) {
			t.Fatal("reflection did not populate the cold catalog")
		}
		time.Sleep(10 * time.Millisecond)
	}
	const name = "actions__QueryActionRequests"
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	query := listed.Tools[slices.IndexFunc(listed.Tools, func(tool *mcp.Tool) bool { return tool.Name == name })]
	binding := hosts.Bindings()[slices.IndexFunc(hosts.Bindings(), func(b *directtools.Binding) bool { return b.Name == "QueryActionRequests" })]
	// A direct tool is the RPC's own help under its configured group title, never an Action's.
	if query.Title != "Test actions: QueryActionRequests" || query.Description != binding.Description {
		t.Errorf("tool = %q, %q; want the group title and the RPC's description %q", query.Title, query.Description, binding.Description)
	}
	before := calls.Load()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{}})
	if err != nil || result.IsError || before == 0 || calls.Load() != before {
		t.Fatalf("result=%v err=%v catalog calls %d -> %d", result, err, before, calls.Load())
	}
	const guideName = "test_docs__GetGuide"
	if !slices.ContainsFunc(listed.Tools, func(tool *mcp.Tool) bool { return tool.Name == guideName }) ||
		slices.ContainsFunc(listed.Tools, func(tool *mcp.Tool) bool { return tool.Name == "get_guide" }) {
		t.Fatal("expected only the generated guide tool")
	}
	result, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: guideName, Arguments: map[string]any{"path": "/test_page.md"}})
	if err != nil || result.IsError || calls.Load() != before {
		t.Fatalf("read guide: result=%v err=%v catalog calls %d -> %d", result, err, before, calls.Load())
	}
	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var guide docspb.GetGuideResponse
	if err := json.Unmarshal(encoded, &guide); err != nil || guide.GetPath() != "/test_page.md" || guide.GetMarkdown() != "# Example guide" {
		t.Fatalf("guide = %s, decode error = %v", encoded, err)
	}

	const post = "threads__PostThreadMessage"
	if !slices.ContainsFunc(listed.Tools, func(tool *mcp.Tool) bool {
		return tool.Name == post && tool.Annotations != nil && !tool.Annotations.ReadOnlyHint
	}) {
		t.Fatal("missing reflected write or incorrect read-only hint")
	}
	result, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: post, Arguments: map[string]any{"thread_id": "a57ce162-f3ee-4c1c-ab10-1187e10ae123", "idempotency_key": "one", "body": "hello"}})
	if err != nil || !result.IsError || writer.calls.Load() != 1 || calls.Load() != before {
		t.Fatalf("denied write: %v error=%v receiver=%d Actions=%d -> %d", result, err, writer.calls.Load(), before, calls.Load())
	}
	// The receiver's refusal reaches the agent.
	if got := text(t, result); !strings.Contains(got, "not a participant") {
		t.Errorf("denied write answered %q, want the receiver's reason", got)
	}
	result, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: post, Arguments: map[string]any{"thread_id": 5, "idempotency_key": "two", "body": "hello"}})
	if err != nil || !result.IsError || writer.calls.Load() != 1 {
		t.Fatalf("mistyped write: %v error=%v receiver=%d", result, err, writer.calls.Load())
	}
	if got := text(t, result); !strings.Contains(got, "thread_id") {
		t.Errorf("mistyped write answered %q, want the refused field", got)
	}
}

func TestEveryListedToolHasAClaudeCompatibleRootSchema(t *testing.T) {
	catalog := proto.CloneOf(directCatalog)
	schema, err := structpb.NewStruct(map[string]any{
		"type": "object",
		"properties": map[string]any{"first": map[string]any{
			"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "boolean"}},
		}, "second": map[string]any{"type": "string"}},
		"oneOf": []any{map[string]any{"required": []any{"first"}}, map[string]any{"required": []any{"second"}}},
		"anyOf": []any{map[string]any{"required": []any{"first"}}, map[string]any{"required": []any{"second"}}},
		"allOf": []any{map[string]any{"properties": map[string]any{
			"branch_only": map[string]any{"type": "string"},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	catalog.ActionGroups[0].Actions[0].InputSchema = schema
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	h := newReflectedActionHarness(t, (&recordingCore{}).core(map[string]proto.Message{
		"ListActionGroups": catalog,
		"GetActionPolicy": &pb.GetActionPolicyResponse{ActionPolicy: &pb.CallerActionPolicy{
			AutoApprovalCandidates: []*pb.AutoApprovalCandidate{{Group: "test-mcp", Name: "alpha"}},
		}},
	}, noWatch), Options{MaxWaitSeconds: 2.5, Logger: logger})
	session := h.connect(t, callerToken)
	var cursor string
	seen := map[string]bool{}
	for {
		listed, err := session.ListTools(t.Context(), &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range listed.Tools {
			seen[tool.Name] = true
			schema := decoded(t, tool.InputSchema)
			if schema["type"] != "object" {
				t.Errorf("%s schema has type %v, want object", tool.Name, schema["type"])
			}
			for _, key := range []string{"oneOf", "anyOf", "allOf"} {
				if _, present := schema[key]; present {
					t.Errorf("%s schema advertises top-level %s", tool.Name, key)
				}
			}
			switch tool.Name {
			case waitForActionName:
				properties := decoded(t, schema["properties"])
				waitSeconds := decoded(t, properties["wait_seconds"])
				if waitSeconds["maximum"] != json.Number("2.5") {
					t.Errorf("wait_seconds maximum = %v, want the instance cap of 2.5", waitSeconds["maximum"])
				}
			case "test-mcp__alpha":
				properties := decoded(t, schema["properties"])
				if decoded(t, properties["first"])["anyOf"] == nil {
					t.Error("nested anyOf was removed")
				}
			}
		}
		cursor = listed.NextCursor
		if cursor == "" {
			break
		}
	}
	for _, name := range []string{waitForActionName, "get_action_request", "test_actions__QueryActionRequests", "test_actions__SubmitActionRequest", "test-mcp__alpha"} {
		if !seen[name] {
			t.Errorf("listing did not cover %s", name)
		}
	}
	// Wait for HTTP handlers to finish before reading their shared log buffer.
	h.server.Close()
	decoder := json.NewDecoder(&logs)
	var warnedTools []string
	for {
		var record struct {
			Level string `json:"level"`
			Tool  string `json:"tool"`
		}
		if err := decoder.Decode(&record); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatal(err)
		}
		if record.Level == slog.LevelWarn.String() && record.Tool != "" {
			warnedTools = append(warnedTools, record.Tool)
		}
	}
	if !slices.Equal(warnedTools, []string{"test-mcp__alpha"}) {
		t.Errorf("warned about %v, want only the schema with a branch declaring properties", warnedTools)
	}
}
