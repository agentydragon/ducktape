package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/cli/cliconfig"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_rulespb"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

const (
	testCredential = "agentplane-credential-test-placeholder"
	missingID      = "00000000-0000-0000-0000-00000000dead"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// cli is one invocation of the command with a fixed environment.
type cli struct {
	stdout, stderr syncBuffer
	app            *app
}

func newCLI(env map[string]string, stdin string) *cli {
	c := &cli{}
	c.app = newApp(func(name string) string { return env[name] }, strings.NewReader(stdin), &c.stdout, &c.stderr)
	return c
}

// run executes the command line and returns the exit status.
func (c *cli) run(args ...string) int {
	return c.app.execute(args)
}

// invoke runs one command line and returns its exit status, stdout and stderr.
func invoke(env map[string]string, args ...string) (int, string, string) {
	c := newCLI(env, "")
	code := c.run(args...)
	return code, c.stdout.String(), c.stderr.String()
}

// testServices are the services tests list, under the names staging gives them.
var testServices = map[string]string{
	"actions":      action_servicepb.ActionService_ServiceDesc.ServiceName,
	"egress_rules": egressrulespb.EgressRulesService_ServiceDesc.ServiceName,
	"environments": environmentpb.EnvironmentService_ServiceDesc.ServiceName,
	"history":      historypb.HistoryService_ServiceDesc.ServiceName,
	"sessions":     dispatcherpb.SessionDispatcherService_ServiceDesc.ServiceName,
	"test_docs":    docspb.DocsService_ServiceDesc.ServiceName,
}

// listService lists testServices[name] at url in env's service list, keeping the entries already there, and returns env.
func listService(env map[string]string, name, url string) map[string]string {
	services := &cliconfig.RpcServices{}
	if raw := env[invocation.RPCServicesVariable]; raw != "" {
		if err := protojson.Unmarshal([]byte(raw), services); err != nil {
			panic(err)
		}
	}
	services.Services = slices.DeleteFunc(services.Services, func(entry *cliconfig.RpcService) bool { return entry.GetName() == name })
	services.Services = append(services.Services, &cliconfig.RpcService{
		Name: proto.String(name), Service: proto.String(testServices[name]), Url: proto.String(url),
	})
	encoded, err := protojson.Marshal(services)
	if err != nil {
		panic(err)
	}
	env[invocation.RPCServicesVariable] = string(encoded)
	return env
}

func actionsEnv(baseURL string) map[string]string {
	return listService(map[string]string{"AGENTPLANE_ACTIONS_CREDENTIAL": testCredential}, "actions", baseURL)
}

func notificationsEnv(baseURL string) map[string]string {
	return listService(map[string]string{
		"AGENTPLANE_SESSIONS_CREDENTIAL": testCredential,
		"AGENTPLANE_SESSION_ID":          "test-session",
	}, "sessions", baseURL)
}

func egressEnv(baseURL string) map[string]string {
	return listService(map[string]string{"AGENTPLANE_EGRESS_RULES_CREDENTIAL": testCredential}, "egress_rules", baseURL)
}

func decodeObject(t *testing.T, text string) map[string]any {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal([]byte(text), &object); err != nil {
		t.Fatalf("not a JSON object: %q: %v", text, err)
	}
	return object
}

// errorOf is the error envelope on the last line of stderr.
func errorOf(t *testing.T, stderr string) invocation.APIError {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	var parsed invocation.Envelope
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &parsed); err != nil {
		t.Fatalf("stderr does not end in an error envelope: %q: %v", stderr, err)
	}
	return parsed.Error
}

func jsonLines(t *testing.T, stdout string) []map[string]any {
	t.Helper()
	var objects []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(stdout), "\n") {
		if line != "" {
			objects = append(objects, decodeObject(t, line))
		}
	}
	return objects
}

// unaryLog captures requests before dispatch, including calls that return errors.
// Never block the handler waiting for a test to drain a request channel.
type unaryLog struct {
	mu       sync.Mutex
	requests []proto.Message
	headers  []string
}

func (l *unaryLog) newServer() *grpc.Server {
	return grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		l.mu.Lock()
		l.requests = append(l.requests, req.(proto.Message))
		l.headers = append(l.headers, metadata.ValueFromIncomingContext(ctx, "authorization")...)
		l.mu.Unlock()
		return handler(ctx, req)
	}))
}

func (l *unaryLog) authorization() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.headers)
}

func received[T proto.Message](l *unaryLog) []T {
	l.mu.Lock()
	defer l.mu.Unlock()
	var matching []T
	for _, call := range l.requests {
		if request, ok := call.(T); ok {
			matching = append(matching, request)
		}
	}
	return matching
}

func onlyRequest[T proto.Message](t *testing.T, l *unaryLog) T {
	t.Helper()
	requests := received[T](l)
	if len(requests) != 1 {
		t.Fatalf("got %d requests of type %T, want one", len(requests), *new(T))
	}
	return requests[0]
}

type actionCallRecord struct {
	method        string
	authorization []string
}

type actionFake struct {
	action_servicepb.UnimplementedActionServiceServer
	mu    sync.Mutex
	calls []actionCallRecord

	listGroups    func(context.Context, *action_servicepb.ListActionGroupsRequest) (*action_servicepb.ListActionGroupsResponse, error)
	getAction     func(context.Context, *action_servicepb.GetActionRequest) (*action_servicepb.GetActionResponse, error)
	submit        func(context.Context, *action_servicepb.SubmitActionRequestRequest) (*action_servicepb.SubmitActionRequestResponse, error)
	queryRequests func(context.Context, *action_servicepb.QueryActionRequestsRequest) (*action_servicepb.QueryActionRequestsResponse, error)
	getRequest    func(context.Context, *action_servicepb.GetActionRequestRequest) (*action_servicepb.GetActionRequestResponse, error)
	watchRequest  func(*action_servicepb.WatchActionRequestRequest, grpc.ServerStreamingServer[action_servicepb.WatchActionRequestResponse]) error
	cancelRequest func(context.Context, *action_servicepb.CancelActionRequestRequest) (*action_servicepb.CancelActionRequestResponse, error)
	listEvents    func(context.Context, *action_servicepb.ListActionRequestEventsRequest) (*action_servicepb.ListActionRequestEventsResponse, error)
}

func newActionFake(t *testing.T) (*actionFake, string) {
	t.Helper()
	for _, variable := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(variable, "")
	}
	server := grpc.NewServer()
	fake := &actionFake{}
	action_servicepb.RegisterActionServiceServer(server, fake)
	if err := discovery.Register(server, &action_servicepb.ActionService_ServiceDesc); err != nil {
		t.Fatal(err)
	}
	address := grpcserver.Serve(t, server)
	return fake, "http://" + address
}

func (s *actionFake) record(ctx context.Context, method string) {
	md, _ := metadata.FromIncomingContext(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, actionCallRecord{method: method, authorization: md.Get("authorization")})
}

func (s *actionFake) callLog() []actionCallRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func (s *actionFake) count(method string) int {
	count := 0
	for _, call := range s.callLog() {
		if call.method == method {
			count++
		}
	}
	return count
}

func (s *actionFake) ListActionGroups(ctx context.Context, request *action_servicepb.ListActionGroupsRequest) (*action_servicepb.ListActionGroupsResponse, error) {
	s.record(ctx, "ListActionGroups")
	if s.listGroups != nil {
		return s.listGroups(ctx, request)
	}
	return &action_servicepb.ListActionGroupsResponse{}, nil
}

func (s *actionFake) GetAction(ctx context.Context, request *action_servicepb.GetActionRequest) (*action_servicepb.GetActionResponse, error) {
	s.record(ctx, "GetAction")
	if s.getAction != nil {
		return s.getAction(ctx, request)
	}
	return nil, status.Error(codes.NotFound, "Action not found")
}

func (s *actionFake) GetActionPolicy(ctx context.Context, _ *action_servicepb.GetActionPolicyRequest) (*action_servicepb.GetActionPolicyResponse, error) {
	s.record(ctx, "GetActionPolicy")
	return &action_servicepb.GetActionPolicyResponse{ActionPolicy: &action_servicepb.CallerActionPolicy{}}, nil
}

func (s *actionFake) SubmitActionRequest(ctx context.Context, request *action_servicepb.SubmitActionRequestRequest) (*action_servicepb.SubmitActionRequestResponse, error) {
	s.record(ctx, "SubmitActionRequest")
	if s.submit != nil {
		return s.submit(ctx, request)
	}
	return &action_servicepb.SubmitActionRequestResponse{ActionRequest: testActionRequest("test-request-id", action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING)}, nil
}

func (s *actionFake) QueryActionRequests(ctx context.Context, request *action_servicepb.QueryActionRequestsRequest) (*action_servicepb.QueryActionRequestsResponse, error) {
	s.record(ctx, "QueryActionRequests")
	if s.queryRequests != nil {
		return s.queryRequests(ctx, request)
	}
	return &action_servicepb.QueryActionRequestsResponse{}, nil
}

func (s *actionFake) GetActionRequest(ctx context.Context, request *action_servicepb.GetActionRequestRequest) (*action_servicepb.GetActionRequestResponse, error) {
	s.record(ctx, "GetActionRequest")
	if s.getRequest != nil {
		return s.getRequest(ctx, request)
	}
	return nil, status.Error(codes.NotFound, "Action request not found")
}

func (s *actionFake) WatchActionRequest(request *action_servicepb.WatchActionRequestRequest, stream grpc.ServerStreamingServer[action_servicepb.WatchActionRequestResponse]) error {
	s.record(stream.Context(), "WatchActionRequest")
	if s.watchRequest != nil {
		return s.watchRequest(request, stream)
	}
	return status.Error(codes.Unimplemented, "WatchActionRequest not configured")
}

func (s *actionFake) CancelActionRequest(ctx context.Context, request *action_servicepb.CancelActionRequestRequest) (*action_servicepb.CancelActionRequestResponse, error) {
	s.record(ctx, "CancelActionRequest")
	if s.cancelRequest != nil {
		return s.cancelRequest(ctx, request)
	}
	return &action_servicepb.CancelActionRequestResponse{
		Outcome:       action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_CANCELLED,
		ActionRequest: testActionRequest(request.GetRequestId(), action_servicepb.ActionState_ACTION_STATE_CANCELLED),
	}, nil
}

func (s *actionFake) ListActionRequestEvents(ctx context.Context, request *action_servicepb.ListActionRequestEventsRequest) (*action_servicepb.ListActionRequestEventsResponse, error) {
	s.record(ctx, "ListActionRequestEvents")
	if s.listEvents != nil {
		return s.listEvents(ctx, request)
	}
	return &action_servicepb.ListActionRequestEventsResponse{}, nil
}

func testActionRequest(id string, state action_servicepb.ActionState) *action_servicepb.ActionRequest {
	return &action_servicepb.ActionRequest{
		Id: id, IdempotencyKey: "test-idempotency-key",
		Action:    &action_servicepb.ActionIdentity{Group: "test-group", Name: "test-action"},
		Arguments: &structpb.Struct{Fields: map[string]*structpb.Value{}},
		Title:     "test action title", State: state, Version: 1,
	}
}
