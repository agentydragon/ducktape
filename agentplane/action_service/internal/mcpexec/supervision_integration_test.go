package mcpexec

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/linkage"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestTheGroupOffersTheServersToolsAsItsActions(t *testing.T) {
	server := newServer()
	server.AddTool(&mcp.Tool{
		Name: "test_annotated", Title: "Test title", Description: "test description", InputSchema: textSchema,
		Annotations: &mcp.ToolAnnotations{
			Title: "Test annotation title", ReadOnlyHint: true, DestructiveHint: new(false), IdempotentHint: true,
			OpenWorldHint: new(true),
		},
	}, answering(&calls{}, textResult("unused")))
	server.AddTool(&mcp.Tool{Name: "test_bare", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	// A name the catalog cannot key is left out, not the whole list.
	server.AddTool(&mcp.Tool{Name: "Test.Unkeyed", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	groups := mcpGroup(t, httpConfig(newUpstream(t, server, nil).url()))
	before := time.Now()
	supervise(t, groups, nil, executorTiming())

	g := awaitGroup(t, groups, offering("test_annotated", "test_bare"))
	annotated, bare := g.Actions["test_annotated"], g.Actions["test_bare"]
	if annotated.Description != "test description" || *annotated.Title != "Test title" {
		t.Errorf("test_annotated is %+v", annotated)
	}
	jsonassert.SameValue(t, annotated.InputSchema, textSchema)
	if a := annotated.Annotations; a == nil || *a.Title != "Test annotation title" || !*a.ReadOnlyHint ||
		*a.DestructiveHint || !*a.IdempotentHint || !*a.OpenWorldHint {
		t.Errorf("test_annotated's annotations are %+v", annotated.Annotations)
	}
	if bare.Description != "MCP tool test_bare" || bare.Title != nil || bare.Annotations != nil {
		t.Errorf("test_bare is %+v", bare)
	}
	h := g.Health
	if h.State != action_servicepb.McpLifecycle_MCP_LIFECYCLE_AVAILABLE || h.Reason != nil || h.Detail != nil ||
		h.RetryAt != nil || h.LastDiscoveryAt.AsTime().Before(before) || h.Failures != 0 {
		t.Errorf("health %v", h)
	}
}

func TestTheGroupFollowsTheToolsTheServerSaysChanged(t *testing.T) {
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_first", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	groups := mcpGroup(t, httpConfig(newUpstream(t, server, nil).url()))
	// The periodic refresh interval exceeds the test deadline.
	supervise(t, groups, nil, executorTiming())
	awaitGroup(t, groups, offering("test_first"))

	server.AddTool(&mcp.Tool{Name: "test_second", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	awaitGroup(t, groups, offering("test_first", "test_second"))
	server.RemoveTools("test_first")
	awaitGroup(t, groups, offering("test_second"))
	server.AddTool(&mcp.Tool{Name: "test_second", Description: "test changed", InputSchema: objectSchema},
		answering(&calls{}, textResult("unused")))
	awaitGroup(t, groups, func(g *catalog.Group) bool {
		return offering("test_second")(g) && g.Actions["test_second"].Description == "test changed"
	})
}

func TestTheGroupReadsTheToolsAgainEveryRefresh(t *testing.T) {
	first := newServer()
	first.AddTool(&mcp.Tool{Name: "test_first", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	// A stateless server sends no notification. Even a long SDK cache hint must not mask a change.
	first.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			result, err := next(ctx, method, req)
			if page, ok := result.(*mcp.ListToolsResult); ok {
				page.TTLMs = int(time.Hour.Milliseconds())
			}
			return result, err
		}
	})
	u := newUpstream(t, first, &mcp.StreamableHTTPOptions{Stateless: true})
	groups := mcpGroup(t, httpConfig(u.url()))
	timing := executorTiming()
	timing.Refresh = 50 * time.Millisecond
	supervise(t, groups, nil, timing)
	awaitGroup(t, groups, offering("test_first"))

	second := newServer()
	second.AddTool(&mcp.Tool{Name: "test_second", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	u.server.Store(second)
	awaitGroup(t, groups, offering("test_second"))
}

func TestANotificationFencesAnInFlightListUntilRediscovery(t *testing.T) {
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_tool", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	u := newUpstream(t, server, nil)
	groups := mcpGroup(t, httpConfig(u.url()))
	s := supervise(t, groups, nil, executorTiming())
	initial := awaitGroup(t, groups, offering("test_tool"))
	first := u.holdNextList()
	defer first.open()
	server.RemoveTools("test_tool")
	first.awaitStarted(t)
	if g := group(t, groups); g.Available || len(g.Actions) != 0 {
		t.Fatalf("still offering removed tool while refreshing: %+v", g)
	}
	// Deliver a second notification while the first refresh is blocked. Its response
	// must never be published, even briefly, before the second refresh completes.
	second := u.holdNextList()
	defer second.open()
	s.mu.Lock()
	client := s.current.client
	s.mu.Unlock()
	s.invalidate(client)
	first.open()
	second.awaitStarted(t)
	if g := group(t, groups); g.Available || !g.Health.LastDiscoveryAt.AsTime().Equal(initial.Health.LastDiscoveryAt.AsTime()) {
		t.Fatalf("superseded discovery was published: %v", g.Health)
	}
	second.open()
	awaitGroup(t, groups, offering())
}

func TestSlowRefreshWithdrawsExpiredToolsAndRecovers(t *testing.T) {
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_tool", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	u := newUpstream(t, server, &mcp.StreamableHTTPOptions{Stateless: true})
	groups := mcpGroup(t, httpConfig(u.url()))
	timing := executorTiming()
	timing.Refresh = 500 * time.Millisecond
	s := supervise(t, groups, nil, timing)
	awaitGroup(t, groups, offering("test_tool"))
	listing := u.holdNextList()
	defer listing.open()
	listing.awaitStarted(t)
	awaitGroup(t, groups, unavailableFor(action_servicepb.McpUnavailableReason_MCP_UNAVAILABLE_REASON_DISCOVERY_FAILED, anyDetail))
	if pinned := s.pin(); pinned != nil {
		pinned.calls.Done()
		t.Fatal("pinned an expired catalog")
	}
	listing.open()
	awaitGroup(t, groups, offering("test_tool"))
}

func TestIdleSessionClosureWithdrawsToolsUntilNewDiscovery(t *testing.T) {
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_tool", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	u := newUpstream(t, server, nil)
	groups := mcpGroup(t, httpConfig(u.url()))
	s := supervise(t, groups, nil, executorTiming())
	awaitGroup(t, groups, offering("test_tool"))
	s.mu.Lock()
	old := s.current.client
	s.mu.Unlock()
	listing := u.holdNextList()
	defer listing.open()
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	listing.awaitStarted(t)
	if g := group(t, groups); g.Available || len(g.Actions) != 0 {
		t.Fatalf("still offering closed session: %+v", g)
	}
	listing.open()
	awaitGroup(t, groups, offering("test_tool"))
	s.invalidate(old)
	if !offering("test_tool")(group(t, groups)) {
		t.Fatal("late notification withdrew replacement session")
	}
}

func TestAToolWithAnUnusableSchemaAndOtherToolsAreOffered(t *testing.T) {
	mixed := newServer()
	mixed.AddTool(&mcp.Tool{Name: "test_good", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	mixed.AddTool(&mcp.Tool{
		Name: "test_invalid", InputSchema: json.RawMessage(`{"type": "object", "properties": {"test": {"type": 1}}}`),
	}, answering(&calls{}, textResult("unused")))
	u := newUpstream(t, mixed, &mcp.StreamableHTTPOptions{Stateless: true})
	groups := mcpGroup(t, httpConfig(u.url()))
	supervise(t, groups, nil, executorTiming())
	g := awaitGroup(t, groups, offering("test_good", "test_invalid"))
	if g.Actions["test_invalid"].InputSchemaValidation.GetStatus() != action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED || g.Actions["test_good"].InputSchemaValidation.GetStatus() != action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_ENFORCED {
		t.Errorf("warnings = %v", g.Actions)
	}
}

func TestAWarningClearsWhenTheServersSchemaIsFixed(t *testing.T) {
	invalid := newServer()
	invalid.AddTool(&mcp.Tool{
		Name: "test_invalid", InputSchema: json.RawMessage(`{"type": "object", "properties": {"test": {"type": 1}}}`),
	}, answering(&calls{}, textResult("unused")))
	u := newUpstream(t, invalid, &mcp.StreamableHTTPOptions{Stateless: true})
	groups := mcpGroup(t, httpConfig(u.url()))
	timing := executorTiming()
	timing.Refresh = 50 * time.Millisecond
	supervise(t, groups, nil, timing)
	g := awaitGroup(t, groups, offering("test_invalid"))
	if g.Actions["test_invalid"].InputSchemaValidation.GetStatus() != action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED {
		t.Fatal("unusable schema has no warning")
	}

	fixed := newServer()
	fixed.AddTool(&mcp.Tool{Name: "test_invalid", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	u.server.Store(fixed)
	awaitGroup(t, groups, func(g *catalog.Group) bool {
		return offering("test_invalid")(g) && g.Actions["test_invalid"].InputSchemaValidation.GetStatus() == action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_ENFORCED
	})
}

func TestAServerThatIsDownLeavesItsGroupUnavailableUntilItIsBack(t *testing.T) {
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_tool", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	u := newUpstream(t, server, nil)
	u.down.Store(true)
	groups := mcpGroup(t, httpConfig(u.url()))
	supervise(t, groups, nil, executorTiming())
	g := awaitGroup(t, groups, unavailableAndRetryingFor(action_servicepb.McpUnavailableReason_MCP_UNAVAILABLE_REASON_CONNECT_FAILED, anyDetail))
	if g.Health.State != action_servicepb.McpLifecycle_MCP_LIFECYCLE_DISCONNECTED || g.Health.Failures == 0 ||
		g.Health.RetryAt == nil {
		t.Errorf("health %v", g.Health)
	}

	u.down.Store(false)
	g = awaitGroup(t, groups, offering("test_tool"))
	// The failures stay counted until the group has stayed offered for Timing.Stable, so a server that fails again
	// right after it came back keeps backing off.
	if g.Health.Failures == 0 || g.Health.RetryAt != nil {
		t.Errorf("health %v", g.Health)
	}
}

func TestConfiguredHeadersAndAMountedBearerAreSentOnEveryRequest(t *testing.T) {
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_tool", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	u := newUpstream(t, server, nil)
	bearer := filepath.Join(t.TempDir(), "test-bearer")
	groups := mcpGroup(t, `{"transport": "streamable-http", "url": "`+u.url()+`", "auth": "static_bearer",
		"bearer_file": "`+bearer+`", "headers": {"X-Test-Header": "test-value"}}`)
	supervise(t, groups, nil, executorTiming())
	connectFailed := action_servicepb.McpUnavailableReason_MCP_UNAVAILABLE_REASON_CONNECT_FAILED
	// The bearer is read for each session, so one mounted after the service started is used.
	awaitGroup(t, groups, unavailableFor(connectFailed, func(detail string) bool { return strings.Contains(detail, "unavailable") }))
	if err := os.WriteFile(bearer, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitGroup(t, groups, unavailableFor(connectFailed, func(detail string) bool { return strings.Contains(detail, "empty") }))
	if err := os.WriteFile(bearer, []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitGroup(t, groups, offering("test_tool"))

	received := u.received()
	if len(received) == 0 {
		t.Fatal("no request reached the server")
	}
	for _, headers := range received {
		if headers.Get("Authorization") != "Bearer test-token" || headers.Get("X-Test-Header") != "test-value" {
			t.Errorf("a request carried %v", headers)
		}
	}
}

// link records serverID's linkage holding token, as the linkage flow does: expiresAt nil gives a token without an
// expiry, and refreshFailure the action a failed refresh asks for.
func (f fixture) link(t *testing.T, serverID, token string, expiresAt *time.Time, refreshFailure *string) {
	t.Helper()
	var failureError *string
	if refreshFailure != nil {
		failureError = new("test refresh failure")
	}
	var state uuid.UUID
	if err := f.db.QueryRowContext(t.Context(), `
		INSERT INTO mcp_oauth_token_state (id, server_id, access_token, token_type, scope, expires_at, token_revision,
			updated_at, refresh_failure_count, refresh_failure_action, refresh_failure_error)
		VALUES ($1, $2, $3, 'Bearer', '[]', $4, 1, now(), 0, $5, $6)
		ON CONFLICT (server_id) DO UPDATE SET access_token = excluded.access_token, expires_at = excluded.expires_at,
			refresh_failure_action = excluded.refresh_failure_action,
			refresh_failure_error = excluded.refresh_failure_error
		RETURNING id`,
		uuid.New(), serverID, token, expiresAt, refreshFailure, failureError).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(t.Context(), `
		INSERT INTO mcp_server_linkage (server_id, server_url, revision, scopes, token_state_id)
		VALUES ($1, 'https://mcp.test.example/mcp', 1, '[]', $2)
		ON CONFLICT (server_id) DO UPDATE SET token_state_id = excluded.token_state_id`, serverID, state); err != nil {
		t.Fatal(err)
	}
}

// linkages are the OAuth linkages of the database, where testGroup is the one server configured.
func (f fixture) linkages(t *testing.T) *linkage.Authority {
	t.Helper()
	authority, err := linkage.New(f.db, map[string]*actionconfig.McpServer{testGroup: {
		ServerId: new(testGroup), ServerUrl: new("https://mcp.test.example/mcp"), Client: &actionconfig.McpServer_ClientId{ClientId: "test-client"},
		RedirectUri: new("https://actions.test.example/callback"),
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return authority
}

func oauthConfig(url string) string {
	return `{"transport": "streamable-http", "url": "` + url + `", "auth": "oauth", "server_id": "` + testGroup + `"}`
}

var linkageUnavailable = action_servicepb.McpUnavailableReason_MCP_UNAVAILABLE_REASON_LINKAGE_UNAVAILABLE

func TestAnOAuthGroupWaitsForItsLinkageAndSendsItsCurrentToken(t *testing.T) {
	f := newFixture(t)
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_tool", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	u := newUpstream(t, server, nil)
	groups := mcpGroup(t, oauthConfig(u.url()))
	supervise(t, groups, f.linkages(t), executorTiming())
	awaitGroup(t, groups, unavailableFor(linkageUnavailable, func(detail string) bool { return detail == "no account is linked" }))

	expired := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	f.link(t, testGroup, "test-expired-token", &expired, nil)
	awaitGroup(t, groups, unavailableFor(linkageUnavailable, func(detail string) bool {
		return detail == "the access token expired at 2026-01-02 03:04:05 UTC and has not been refreshed"
	}))
	f.link(t, testGroup, "test-degraded-token", nil, new("reconnect"))
	awaitGroup(t, groups, unavailableFor(linkageUnavailable, func(detail string) bool {
		return strings.Contains(detail, "link the account again")
	}))
	// A refresh that is still being retried leaves the token usable.
	f.link(t, testGroup, "test-first-token", nil, new("retrying"))
	awaitGroup(t, groups, offering("test_tool"))
	if len(u.received()) == 0 {
		t.Fatal("no request reached the server")
	}
	for _, headers := range u.received() {
		if headers.Get("Authorization") != "Bearer test-first-token" {
			t.Errorf("a request carried %q", headers.Get("Authorization"))
		}
	}

	// The next discovery must use a fresh session under the refreshed credential.
	f.link(t, testGroup, "test-second-token", nil, nil)
	server.AddTool(&mcp.Tool{Name: "test_second", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	awaitGroup(t, groups, offering("test_tool", "test_second"))
	if !slices.ContainsFunc(u.received(), func(headers http.Header) bool {
		return headers.Get("Authorization") == "Bearer test-second-token"
	}) {
		t.Error("no request carried the refreshed token")
	}
}

func TestCredentialRotationDuringDiscoveryDiscardsTheOldCatalog(t *testing.T) {
	f := newFixture(t)
	f.link(t, testGroup, "test-token", nil, nil)
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_tool", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	u := newUpstream(t, server, &mcp.StreamableHTTPOptions{Stateless: true})
	groups := mcpGroup(t, oauthConfig(u.url()))
	old := u.holdNextList()
	defer old.open()
	supervise(t, groups, f.linkages(t), executorTiming())
	old.awaitStarted(t)
	// Simulate a missed linkage notification. The old response must not become runnable.
	f.link(t, testGroup, "test-new-account", nil, nil)
	fresh := u.holdNextList()
	defer fresh.open()
	old.open()
	fresh.awaitStarted(t)
	if g := group(t, groups); g.Available || g.Health.LastDiscoveryAt != nil {
		t.Fatalf("published discovery under replaced credential: %v", g.Health)
	}
	fresh.open()
	awaitGroup(t, groups, offering("test_tool"))
}

// Only the notification can trigger rediscovery within the test deadline.
func TestAGroupReadsItsLinkageAgainWhenToldItChanged(t *testing.T) {
	f := newFixture(t)
	server := newServer()
	server.AddTool(&mcp.Tool{Name: "test_tool", InputSchema: objectSchema}, answering(&calls{}, textResult("unused")))
	groups := mcpGroup(t, oauthConfig(newUpstream(t, server, nil).url()))
	f.link(t, testGroup, "test-token", nil, nil)
	s := supervise(t, groups, f.linkages(t), executorTiming())
	awaitGroup(t, groups, offering("test_tool"))
	f.link(t, testGroup, "test-token", nil, new("reconnect"))
	s.LinkageChanged()
	awaitGroup(t, groups, unavailableFor(linkageUnavailable, func(detail string) bool {
		return strings.Contains(detail, "link the account again")
	}))
}

func TestAStdioServerRunsWithoutThisProcesssEnvironment(t *testing.T) {
	f := newFixture(t)
	t.Setenv("MCPEXEC_TEST_SECRET", "test-secret")
	command, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(map[string]any{
		"transport": "stdio", "command": command, "env": map[string]string{stdioServerVariable: "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	groups := mcpGroup(t, string(config))
	s := supervise(t, groups, nil, executorTiming())
	awaitGroup(t, groups, offering("test_environment"))
	f.work(t, groups, s.Executor, workerTiming())

	request := f.Await(t, f.allowed(t, "test_environment", `{}`), action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	var result struct {
		StructuredContent struct{ Names []string } `json:"structuredContent"`
	}
	if err := json.Unmarshal(request.Execution.Result, &result); err != nil {
		t.Fatal(err)
	}
	allowed := append(slices.Clone(defaultEnvironment), stdioServerVariable)
	for _, name := range result.StructuredContent.Names {
		if !slices.Contains(allowed, name) {
			t.Errorf("the server's environment holds %s; it may hold %v", name, allowed)
		}
	}
	if !slices.Contains(result.StructuredContent.Names, stdioServerVariable) {
		t.Errorf("the configured variable is missing from %v", result.StructuredContent.Names)
	}
}
