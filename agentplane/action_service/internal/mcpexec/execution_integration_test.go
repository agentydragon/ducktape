package mcpexec

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/dispatchtest"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/linkage"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// offered is a group of server's tools, offered, over a fixture with a worker running its Executions.
func offered(t *testing.T, server *mcp.Server, options *mcp.StreamableHTTPOptions, timing Timing, names ...string) (fixture, *upstream, supervised) {
	t.Helper()
	f := newFixture(t)
	u := newUpstream(t, server, options)
	groups := mcpGroup(t, httpConfig(u.url()))
	s := supervise(t, groups, nil, timing)
	awaitGroup(t, groups, offering(names...))
	f.work(t, groups, s.Executor, workerTiming())
	return f, u, s
}

func TestAnAllowedExecutionCallsTheToolOnceAndKeepsItsWholeAnswer(t *testing.T) {
	echo := &calls{}
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_echo", InputSchema: textSchema}, answering(echo, &mcp.CallToolResult{
		Meta: mcp.Meta{"test": "test-meta"},
		Content: []mcp.Content{
			&mcp.TextContent{Text: "test text"}, &mcp.ImageContent{Data: []byte("test"), MIMEType: "image/png"},
		},
		StructuredContent: map[string]any{"echoed": "test text"},
	}))
	f, _, _ := offered(t, server, nil, executorTiming(), "test_echo")

	request := f.Await(t, f.allowed(t, "test_echo", `{"text": "test text"}`), action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	jsonassert.SameValue(t, request.Execution.Result, json.RawMessage(`{
		"_meta": {"test": "test-meta"},
		"content": [{"type": "text", "text": "test text"}, {"type": "image", "data": "dGVzdA==", "mimeType": "image/png"}],
		"structuredContent": {"echoed": "test text"}
	}`))
	made := echo.made()
	if len(made) != 1 {
		t.Fatalf("the tool was called %d times", len(made))
	}
	jsonassert.SameValue(t, made[0], json.RawMessage(`{"text": "test text"}`))
}

func TestAToolsErrorResultIsItsAnswerUnlessItCannotTellTheOutcome(t *testing.T) {
	for _, test := range []struct {
		name   string
		answer *mcp.CallToolResult
		state  action_servicepb.ActionState
	}{
		{
			"an error result", &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "test failure"}}},
			action_servicepb.ActionState_ACTION_STATE_SUCCEEDED,
		},
		{"an unknown outcome", &mcp.CallToolResult{IsError: true, Content: []mcp.Content{
			&mcp.TextContent{Text: `{"kind": "execution_unknown", "message": "test"}`},
		}}, action_servicepb.ActionState_ACTION_STATE_EXECUTION_UNKNOWN},
	} {
		t.Run(test.name, func(t *testing.T) {
			tool := &calls{}
			server := newServer()
			server.AddTool(&mcp.Tool{Name: "test_tool", InputSchema: objectSchema}, answering(tool, test.answer))
			f, _, _ := offered(t, server, nil, executorTiming(), "test_tool")
			request := f.Await(t, f.allowed(t, "test_tool", `{}`), test.state)
			if test.state == action_servicepb.ActionState_ACTION_STATE_SUCCEEDED {
				jsonassert.SameValue(t, request.Execution.Result, json.RawMessage(`{"content": [{"type": "text", "text": "test failure"}],
					"isError": true}`))
			} else if kind := dispatchtest.ErrorKind(t, request); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_EXECUTION_OUTCOME_UNKNOWN {
				t.Errorf("kind %v", kind)
			}
			if made := tool.made(); len(made) != 1 {
				t.Errorf("the tool was called %d times", len(made))
			}
		})
	}
}

func TestExecutionsReuseSupervisedDiscovery(t *testing.T) {
	echo := &calls{}
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_echo", InputSchema: textSchema}, answering(echo, textResult("ok")))
	f, u, _ := offered(t, server, &mcp.StreamableHTTPOptions{Stateless: true}, executorTiming(), "test_echo")
	for range 3 {
		f.Await(t, f.allowed(t, "test_echo", `{"text":"hello"}`), action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	}
	if got, lists := len(echo.made()), u.lists.Load(); got != 3 || lists != 1 {
		t.Fatalf("tools/call = %d, tools/list = %d, want three calls and only initial discovery", got, lists)
	}
}

func TestExecutionChecksTheRediscoveredSchema(t *testing.T) {
	echo := &calls{}
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_echo", InputSchema: textSchema}, answering(echo, textResult("unused")))
	f, u, s := offered(t, server, nil, executorTiming(), "test_echo")

	server.AddTool(&mcp.Tool{Name: "test_echo", Description: "changed", InputSchema: json.RawMessage(
		`{"type":"object","properties":{"text":{"type":"integer"}}}`,
	)}, answering(echo, textResult("ok")))
	awaitGroup(t, s.groups, func(g *catalog.Group) bool { return g.Actions["test_echo"].Description == "changed" })
	// The fixture writes directly to the store, as if the arguments were admitted before the change.
	request := f.Await(t, f.allowed(t, "test_echo", `{"text":"hello"}`), action_servicepb.ActionState_ACTION_STATE_FAILED)
	if kind := dispatchtest.ErrorKind(t, request); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INCOMPATIBLE_ACTION_SCHEMA {
		t.Errorf("kind %v", kind)
	}
	f.Await(t, f.allowed(t, "test_echo", `{"text":1}`), action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	if got, lists := len(echo.made()), u.lists.Load(); got != 1 || lists != 2 {
		t.Fatalf("tools/call = %d, tools/list = %d, want one call and two discoveries", got, lists)
	}
}

func TestAnExecutionForwardsObjectArgumentsWithThePublishedSchemaWarning(t *testing.T) {
	echo := &calls{}
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_echo", InputSchema: json.RawMessage(
		`{"type":"object","properties":{"text":{"type":1}}}`,
	)}, answering(echo, textResult("ok")))
	f, _, s := offered(t, server, nil, executorTiming(), "test_echo")
	if group(t, s.groups).Actions["test_echo"].InputSchemaValidation.GetStatus() != action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED {
		t.Fatal("expected an input schema warning")
	}
	f.Await(t, f.allowed(t, "test_echo", `{"text":"hello"}`), action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	if got := len(echo.made()); got != 1 {
		t.Fatalf("the backend received %d calls, want 1", got)
	}
}

func TestASessionThatFailsUnderACallEndsItUnknownAndIsReplaced(t *testing.T) {
	g := newGate()
	defer g.open()
	// sessions are the sessions the tools were called on.
	sessions := make(chan string, 4)
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_hang", InputSchema: objectSchema},
		func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			sessions <- request.Session.ID()
			g.hold(ctx)
			return textResult("test late answer"), nil
		})
	server.AddTool(&mcp.Tool{Name: "test_echo", InputSchema: textSchema},
		func(_ context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			sessions <- request.Session.ID()
			return textResult("test text"), nil
		})
	f, u, s := offered(t, server, nil, executorTiming(), "test_echo", "test_hang")

	id := f.allowed(t, "test_hang", `{}`)
	g.awaitStarted(t)
	// The call's connection breaks: the server may have run the tool, so the Execution cannot tell and is never
	// replayed.
	u.http.CloseClientConnections()
	if kind := dispatchtest.ErrorKind(t, f.Await(t, id, action_servicepb.ActionState_ACTION_STATE_EXECUTION_UNKNOWN)); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_EXECUTION_OUTCOME_UNKNOWN {
		t.Errorf("kind %v", kind)
	}
	// The server closes the failed session once the tool it still runs returns.
	g.open()
	awaitGroup(t, s.groups, offering("test_echo", "test_hang"))
	f.Await(t, f.allowed(t, "test_echo", `{"text": "test text"}`), action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	close(sessions)
	var called []string
	for session := range sessions {
		called = append(called, session)
	}
	// Each tool was called once, the second on a session of its own.
	if len(called) != 2 || called[0] == called[1] {
		t.Errorf("the tools were called on the sessions %q", called)
	}
}

// heldLinkages pauses one live credential check between schema validation and lease renewal.
type heldLinkages struct {
	Linkages
	next atomic.Pointer[gate]
}

func (l *heldLinkages) Token(ctx context.Context, serverID string) (*linkage.Token, error) {
	if g := l.next.Swap(nil); g != nil && !g.hold(ctx) {
		return nil, ctx.Err()
	}
	return l.Linkages.Token(ctx, serverID)
}

func linkedEcho(t *testing.T) (fixture, *upstream, supervised, *heldLinkages, *calls) {
	t.Helper()
	f := newFixture(t)
	f.link(t, testGroup, "test-token", nil, nil)
	echo := &calls{}
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_echo", InputSchema: textSchema}, answering(echo, textResult("ok")))
	u := newUpstream(t, server, &mcp.StreamableHTTPOptions{Stateless: true})
	groups := mcpGroup(t, oauthConfig(u.url()))
	linkages := &heldLinkages{Linkages: f.linkages(t)}
	s := supervise(t, groups, linkages, executorTiming())
	awaitGroup(t, groups, offering("test_echo"))
	f.work(t, groups, s.Executor, workerTiming())
	return f, u, s, linkages, echo
}

func TestALeaseLostDuringValidationStopsTheExecutionBeforeTheCall(t *testing.T) {
	f, _, _, linkages, echo := linkedEcho(t)
	check := newGate()
	defer check.open()
	linkages.next.Store(check)
	id := f.allowed(t, "test_echo", `{"text": "test text"}`)
	check.awaitStarted(t)
	// The sweep ends the expired lease as unknown. Only renewal before the call can find it gone.
	if _, err := f.db.ExecContext(t.Context(),
		`UPDATE action_execution SET lease_expires_at = now() WHERE request_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	f.Await(t, id, action_servicepb.ActionState_ACTION_STATE_EXECUTION_UNKNOWN)
	check.open()
	// The worker records the Execution's own outcome over the sweep's once Execute has returned.
	request := f.AwaitRequest(t, id, "reconciliation", func(request store.ActionRequest) bool { return request.Execution.ReconciledAt != nil })
	if request.State != action_servicepb.ActionState_ACTION_STATE_EXECUTION_UNKNOWN || len(echo.made()) != 0 {
		t.Errorf("the request is %s and the tool was called %d times", request.State, len(echo.made()))
	}
}

func TestInvalidationWhileCheckingCredentialsFencesDispatch(t *testing.T) {
	f, u, s, linkages, echo := linkedEcho(t)
	check := newGate()
	defer check.open()
	linkages.next.Store(check)
	id := f.allowed(t, "test_echo", `{"text":"hello"}`)
	check.awaitStarted(t)

	// Even a completed rediscovery of the same schema must fence the previous authorization.
	listing := u.holdNextList()
	defer listing.open()
	s.LinkageChanged()
	listing.awaitStarted(t)
	listing.open()
	awaitGroup(t, s.groups, offering("test_echo"))
	check.open()
	request := f.Await(t, id, action_servicepb.ActionState_ACTION_STATE_FAILED)
	if kind := dispatchtest.ErrorKind(t, request); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_MCP_UNAVAILABLE || len(echo.made()) != 0 {
		t.Fatalf("kind %v, calls %d", kind, len(echo.made()))
	}
}

func TestChangedCredentialCannotUsePriorDiscoveryWithoutANotification(t *testing.T) {
	f, u, s, _, echo := linkedEcho(t)
	listing := u.holdNextList()
	defer listing.open()
	f.link(t, testGroup, "test-new-account", nil, nil)
	request := f.Await(t, f.allowed(t, "test_echo", `{"text":"hello"}`), action_servicepb.ActionState_ACTION_STATE_FAILED)
	if kind := dispatchtest.ErrorKind(t, request); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_MCP_UNAVAILABLE || len(echo.made()) != 0 {
		t.Fatalf("kind %v, calls %d", kind, len(echo.made()))
	}
	listing.awaitStarted(t)
	listing.open()
	awaitGroup(t, s.groups, offering("test_echo"))
	f.Await(t, f.allowed(t, "test_echo", `{"text":"hello"}`), action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	if got := len(echo.made()); got != 1 {
		t.Fatalf("calls after rediscovery = %d", got)
	}
}

func TestAnExecutionPastItsDeadlineEndsUnknown(t *testing.T) {
	g := newGate()
	defer g.open()
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_hang", InputSchema: objectSchema},
		func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			g.hold(ctx)
			return textResult("test late answer"), nil
		})
	timing := executorTiming()
	timing.Execution = 500 * time.Millisecond
	f, _, _ := offered(t, server, nil, timing, "test_hang")

	// The lease renews for as long as the call runs: only the deadline ends it.
	request := f.Await(t, f.allowed(t, "test_hang", `{}`), action_servicepb.ActionState_ACTION_STATE_EXECUTION_UNKNOWN)
	if kind := dispatchtest.ErrorKind(t, request); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_EXECUTION_OUTCOME_UNKNOWN {
		t.Errorf("kind %v", kind)
	}
}

func TestADrainLetsTheCallInFlightFinishWhileItsLeaseAndItsExecutorAreKeptAlive(t *testing.T) {
	echo := &calls{}
	g := newGate()
	defer g.open()
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_echo", InputSchema: textSchema},
		func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			echo.record(request.Params.Arguments)
			g.hold(ctx)
			return textResult("test text"), nil
		})
	f := newFixture(t)
	u := newUpstream(t, server, nil)
	groups := mcpGroup(t, httpConfig(u.url()))
	s := supervise(t, groups, nil, executorTiming())
	awaitGroup(t, groups, offering("test_echo"))
	timing := workerTiming()
	timing.Lease = 600 * time.Millisecond
	timing.Drain = dispatchtest.AwaitBound
	w := f.work(t, groups, s.Executor, timing)

	id := f.allowed(t, "test_echo", `{"text": "test text"}`)
	g.awaitStarted(t)
	var claimed time.Time
	if err := f.db.QueryRowContext(t.Context(), `SELECT lease_expires_at FROM action_execution WHERE request_id = $1`,
		id).Scan(&claimed); err != nil {
		t.Fatal(err)
	}
	drained := time.Now()
	w.Stop()
	s.Stop()

	// The call outlives the lease it was claimed with, and the executor keeps proving itself alive.
	eventually.Within(t, dispatchtest.AwaitBound, func() (bool, string) {
		var expires, heartbeat time.Time
		if err := f.db.QueryRowContext(t.Context(), `
			SELECT
				(SELECT lease_expires_at FROM action_execution WHERE request_id = $1),
				(SELECT max(heartbeat_at) FROM action_executor_heartbeat)`, id).Scan(&expires, &heartbeat); err != nil {
			t.Fatal(err)
		}
		renewed := time.Now().After(claimed) && expires.After(claimed)
		alive := heartbeat.After(drained)
		return renewed && alive, fmt.Sprintf("lease renewed past its window: %t; executor heartbeat since: %t", renewed, alive)
	})
	if expired, err := f.Store.ExpireStaleLeases(t.Context(), time.Second); err != nil || len(expired) != 0 {
		t.Errorf("the sweep ended %v, %v", expired, err)
	}
	if request := f.Get(t, id); request.State != action_servicepb.ActionState_ACTION_STATE_RUNNING {
		t.Errorf("the request is %s", request.State)
	}
	health := group(t, groups).Health
	if health.State != action_servicepb.McpLifecycle_MCP_LIFECYCLE_DRAINING {
		t.Errorf("health %v", health)
	}
	select {
	case <-s.Done:
		t.Fatal("the executor stopped under the call")
	default:
	}

	g.open()
	request := f.Await(t, id, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	jsonassert.SameValue(t, request.Execution.Result, json.RawMessage(`{"content": [{"type": "text", "text": "test text"}]}`))
	if len(echo.made()) != 1 {
		t.Errorf("the tool was called %d times", len(echo.made()))
	}
	channeltest.ClosedWithin(t, dispatchtest.AwaitBound, s.Done, "executor shutdown after the call ended")
	if health := group(t, groups).Health; health.State != action_servicepb.McpLifecycle_MCP_LIFECYCLE_STOPPED {
		t.Errorf("health %v", health)
	}
	if ended := u.ended.Load(); ended != 1 {
		t.Errorf("the session was ended %d times once the executor stopped", ended)
	}
}

// A timeout checking the live schema must not be presented as a schema change or call the tool.
func TestPatternEvaluationFailureIsInternal(t *testing.T) {
	const schema = `{"type":"object","properties":{"value":{"not":{"pattern":"^(?=a)(a+)+$"}}}}`
	calls := &calls{}
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_tool", InputSchema: json.RawMessage(schema)}, answering(calls, textResult("unused")))
	f, _, _ := offered(t, server, nil, executorTiming(), "test_tool")
	args, err := json.Marshal(map[string]any{"value": strings.Repeat("a", 96) + "!"})
	if err != nil {
		t.Fatal(err)
	}
	request := f.Await(t, f.allowed(t, "test_tool", string(args)), action_servicepb.ActionState_ACTION_STATE_FAILED)
	if kind := dispatchtest.ErrorKind(t, request); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INTERNAL {
		t.Errorf("kind %v, want internal", kind)
	}
	if got := calls.made(); len(got) != 0 {
		t.Errorf("tool called %d times", len(got))
	}
}
