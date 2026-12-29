// Package mcpexec runs the Actions of the ActionGroups bound to upstream MCP servers. The Executor of a group keeps a
// session with its server, offers the server's tools as the group's Actions, and calls a tool for each Execution: no
// caller gets an MCP client of its own. An OAuth-backed group stays unavailable until an operator's linkage holds a
// token for its server.
package mcpexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/argumentschema"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sethvargo/go-retry"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Timing is an Executor's intervals and bounds.
type Timing struct {
	// Refresh is the maximum age of a successful discovery. Start the next refresh before it expires.
	Refresh time.Duration
	// Lifecycle bounds connecting, one read of the tools and one read of the linkage.
	Lifecycle time.Duration
	// Execution bounds one Execution, since renewing its lease proves this service alive, not the server: a call the
	// server stops answering would otherwise be renewed for ever.
	Execution time.Duration
	// Stable is how long a group stays offered before its failures are forgotten, so a server that fails again soon
	// after it came back keeps backing off.
	Stable time.Duration
}

func DefaultTiming() Timing {
	return Timing{Refresh: 5 * time.Minute, Lifecycle: 15 * time.Second, Execution: 10 * time.Minute, Stable: 30 * time.Second}
}

// reconnectBackoff paces attempts after a failure, doubling from half a second to thirty with jitter.
var reconnectBackoff = retry.WithCappedDuration(30*time.Second, retry.WithJitterPercent(50, retry.NewExponential(500*time.Millisecond)))

// detailLimit bounds a health detail, whose text the server chooses.
const detailLimit = 2000

// Executor runs the Actions of one MCP group on its server: the worker.Executor of the group, and the supervisor of
// its session (Run).
type Executor struct {
	key      string
	groups   *catalog.Catalog
	server   server
	linkages Linkages
	timing   Timing
	// patternBudget bounds each mirrored tool schema's regex matches, as argumentschema.Compile takes it.
	patternBudget time.Duration
	client        *mcp.Client
	// wakeups asks the supervisor to try again now: the tools or the linkage changed, or a session failed under an
	// Execution.
	wakeups chan struct{}

	mu sync.Mutex
	// current is the session Executions are pinned to; nil while there is none.
	current   *session
	available bool
	// actions are the offered tools' definitions, as the catalog holds them.
	actions map[string]catalog.ActionDefinition
	// A notification invalidates both the published catalog and any discovery already in flight.
	invalidation uint64
	expiry       *time.Timer
	// state, reason, detail, discovered, retryAt and failures are the group's health; see action_servicepb.McpHealth.
	// A zero time is none.
	state      action_servicepb.McpLifecycle
	reason     *action_servicepb.McpUnavailableReason
	detail     *string
	discovered time.Time
	retryAt    time.Time
	failures   int
	// availableSince is when the group was last offered; zero while it is not.
	availableSince time.Time
	draining       bool
	// retiring are the sessions replaced or drained, until they close.
	retiring sync.WaitGroup
}

// session is one session with the server.
type session struct {
	client *mcp.ClientSession
	linked *linkedToken
	// calls counts the Executions pinned to it. It closes once none is after it is replaced.
	calls sync.WaitGroup
	// failed is whether a request on it failed; the supervisor then replaces it. Guarded by the Executor's mu.
	failed bool
}

func (s *session) checkCredential(ctx context.Context) error {
	if s.linked == nil {
		return nil
	}
	_, err := s.linked.read(ctx)
	return err
}

// New is the Executor of the catalog's group key, which binding binds to an MCP server. It withdraws the group's
// Actions until its server lists them; each change to the group is an Update of groups. linkages read the token of a
// server its config authorizes through an operator's OAuth linkage.
//
// An invalid config is refused, and its error names fields, never a value.
func New(
	groups *catalog.Catalog, key string, binding catalog.MCPBinding, linkages Linkages, timing Timing, patternBudget time.Duration,
) (*Executor, error) {
	server, err := parseServer(binding.Config)
	if err != nil {
		return nil, fmt.Errorf("ActionGroup %s has an invalid MCP binding: %w", key, err)
	}
	if _, linked := linkedAccountOf(server); linked && linkages == nil {
		return nil, fmt.Errorf("ActionGroup %s is authorized by an OAuth linkage, and no linkages were given", key)
	}
	if timing.Refresh <= 0 || timing.Lifecycle <= 0 || timing.Execution <= 0 || timing.Stable < 0 {
		return nil, fmt.Errorf("MCP executor intervals must be positive: %+v", timing)
	}
	if patternBudget <= 0 {
		return nil, fmt.Errorf("MCP executor pattern budget %v must be positive", patternBudget)
	}
	e := &Executor{
		key: key, groups: groups, server: server, linkages: linkages, timing: timing, patternBudget: patternBudget,
		wakeups: make(chan struct{}, 1), state: action_servicepb.McpLifecycle_MCP_LIFECYCLE_DISCONNECTED,
	}
	e.client = mcp.NewClient(&mcp.Implementation{Name: "agentplane-action-service"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(_ context.Context, request *mcp.ToolListChangedRequest) {
			e.invalidate(request.Session)
		},
	})
	// Each supervised refresh must reach the server. Otherwise an upstream TTL can extend the
	// snapshot indefinitely or restore an invalidated page from the SDK's cache.
	e.client.AddSendingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			result, err := next(ctx, method, req)
			if page, ok := result.(*mcp.ListToolsResult); ok {
				page.TTLMs = 0
			}
			return result, err
		}
	})
	e.mu.Lock()
	defer e.mu.Unlock()
	e.publish()
	return e, nil
}

// Run supervises the group's session until ctx ends. It connects, offers the server's tools as the group's Actions,
// and refreshes them periodically and whenever the server says they changed. After a failure it withdraws
// the Actions and tries again with backoff, so a server that is down leaves its group unavailable and nothing else:
// the service serves its other groups meanwhile. Once ctx ends the group drains: Run withdraws it, and returns when
// the Executions it holds have ended and its sessions are closed. Call Run once.
func (e *Executor) Run(ctx context.Context) {
	for ctx.Err() == nil {
		select {
		case <-e.wakeups:
		default:
		}
		e.attempt(ctx)
		if ctx.Err() == nil {
			e.sleep(ctx, e.schedule())
		}
	}
	e.mu.Lock()
	e.draining = true
	e.withdraw(nil, "")
	e.state, e.retryAt = action_servicepb.McpLifecycle_MCP_LIFECYCLE_DRAINING, time.Time{}
	e.retire()
	e.publish()
	e.mu.Unlock()

	e.retiring.Wait()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.state = action_servicepb.McpLifecycle_MCP_LIFECYCLE_STOPPED
	e.publish()
}

// attempt brings the group to where its server and linkage let it be now.
func (e *Executor) attempt(ctx context.Context) {
	e.mu.Lock()
	e.retryAt = time.Time{}
	invalidation := e.invalidation
	e.mu.Unlock()
	var credential *linkedToken
	if account, linked := linkedAccountOf(e.server); linked {
		reading, cancel := context.WithTimeout(ctx, e.timing.Lifecycle)
		token, problem, err := linkageToken(reading, e.linkages, account.serverID)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			// Database errors can carry request material; the type names the failure.
			slog.Warn("MCP OAuth linkage read failed; the group stays unavailable", "group", e.key,
				"error_type", fmt.Sprintf("%T", err))
			problem = "reading the OAuth linkage failed: " + e.describe(err)
		}
		if problem != "" {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.withdraw(action_servicepb.McpUnavailableReason_MCP_UNAVAILABLE_REASON_LINKAGE_UNAVAILABLE.Enum(), problem)
			e.retire()
			return
		}
		credential = &linkedToken{
			linkages: e.linkages, serverID: account.serverID, bound: e.timing.Lifecycle,
			fingerprint: sha256.Sum256([]byte(token)),
		}
	}
	e.mu.Lock()
	if e.current != nil && e.current.failed {
		e.retire()
	}
	if e.current != nil && credential != nil && e.current.linked.fingerprint != credential.fingerprint {
		// A different credential can see different tools, even at the same URL.
		e.withdraw(nil, "")
		e.retire()
	}
	s := e.current
	e.mu.Unlock()
	if s == nil {
		var err error
		if s, err = e.connect(ctx, credential); err != nil {
			if ctx.Err() == nil {
				e.mu.Lock()
				defer e.mu.Unlock()
				e.withdraw(action_servicepb.McpUnavailableReason_MCP_UNAVAILABLE_REASON_CONNECT_FAILED.Enum(), e.describe(err))
			}
			return
		}
	}
	e.refresh(ctx, s, invalidation)
}

func (e *Executor) connect(ctx context.Context, credential *linkedToken) (*session, error) {
	e.mu.Lock()
	e.state = action_servicepb.McpLifecycle_MCP_LIFECYCLE_CONNECTING
	e.publish()
	e.mu.Unlock()
	transport, err := e.server.transport(credential)
	if err != nil {
		return nil, err
	}
	connecting, cancel := context.WithTimeout(ctx, e.timing.Lifecycle)
	defer cancel()
	// The session outlives connecting's deadline: go-sdk ties only the handshake to it.
	client, err := e.client.Connect(connecting, transport, nil)
	if err != nil {
		return nil, err
	}
	s := &session{client: client, linked: credential}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.current = s
	// An idle peer can close the session between discoveries. Close during retirement is
	// harmless here because fail checks that s is still current.
	e.retiring.Go(func() {
		_ = client.Wait()
		e.sessionFailed(s, errors.New("MCP session closed"))
	})
	return s, nil
}

// refresh reads the server's tools on s and offers them, unless s failed meanwhile.
func (e *Executor) refresh(ctx context.Context, s *session, invalidation uint64) {
	e.mu.Lock()
	if s.failed || e.invalidation != invalidation {
		e.mu.Unlock()
		return
	}
	e.state = action_servicepb.McpLifecycle_MCP_LIFECYCLE_DISCOVERING
	e.publish()
	e.mu.Unlock()
	listing, cancel := context.WithTimeout(ctx, e.timing.Lifecycle)
	tools, skip, err := e.list(listing, s)
	if err == nil {
		// The last page might have been in flight when the credential changed.
		err = s.checkCredential(listing)
	}
	cancel()
	if ctx.Err() != nil {
		return
	}
	if len(skip) > 0 {
		// Without this the operator would never learn that a tool is missing; only the group's tools are named.
		slog.Warn("MCP tools skipped", "group", e.key, "detail", skip.String())
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var invalid *invalidCatalogError
	switch {
	case errors.As(err, &invalid):
		// The session is sound; the next attempt reads its tools again.
		e.withdraw(action_servicepb.McpUnavailableReason_MCP_UNAVAILABLE_REASON_INVALID_CATALOG.Enum(), invalid.Error())
	case err != nil:
		e.fail(s, action_servicepb.McpUnavailableReason_MCP_UNAVAILABLE_REASON_DISCOVERY_FAILED, err)
	case !s.failed && e.invalidation == invalidation:
		e.offer(tools)
	}
}

func (e *Executor) list(ctx context.Context, s *session) (map[string]tool, skipped, error) {
	var listed []*mcp.Tool
	for tool, err := range s.client.Tools(ctx, nil) {
		if err != nil {
			return nil, nil, err
		}
		listed = append(listed, tool)
	}
	return mirror(listed, e.patternBudget)
}

// schedule is how long the supervisor waits before its next attempt: the refresh interval while the group is offered,
// else the next backoff, which it records in the group's health.
func (e *Executor) schedule() time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.wakeups) != 0 {
		return 0
	}
	if e.available {
		// Leave room for one discovery before expiry. For short intervals still sleep at least half.
		lead := min(e.timing.Lifecycle, e.timing.Refresh/2)
		return time.Until(e.discovered.Add(e.timing.Refresh - lead))
	}
	e.failures++
	delay, _ := reconnectBackoff(uint64(e.failures - 1))
	e.retryAt = time.Now().Add(delay)
	e.publish()
	reason := "none"
	if e.reason != nil {
		reason = e.reason.String()
	}
	slog.Warn("MCP group unavailable; retry scheduled", "group", e.key, "reason", reason, "retry_in", delay)
	return delay
}

// sleep waits for d, a wakeup or the end of ctx.
func (e *Executor) sleep(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-e.wakeups:
	case <-timer.C:
	}
}

// LinkageChanged tells a group authorized by an OAuth linkage that its linkage may have changed: the supervisor reads
// it again now, so a linked, refreshed or lost account takes effect without waiting for the next attempt. Any other
// group ignores it.
func (e *Executor) LinkageChanged() {
	if _, linked := linkedAccountOf(e.server); linked {
		e.invalidate(nil)
	}
}

// invalidate fences discovery and dispatch before waking the supervisor. A retired session's
// tools/list_changed cannot invalidate its replacement. A linkage change applies across sessions.
func (e *Executor) invalidate(client *mcp.ClientSession) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.draining || (client != nil && (e.current == nil || e.current.client != client || e.current.failed)) {
		return
	}
	e.invalidation++
	if e.available {
		e.withdraw(nil, "")
	}
	e.wake()
}

func (e *Executor) wake() {
	select {
	case e.wakeups <- struct{}{}:
	default:
	}
}

// offer makes tools the group's Actions. Callers hold mu.
func (e *Executor) offer(tools map[string]tool) {
	now := time.Now()
	group, exists := e.groups.Group(e.key)
	if !exists {
		panic(fmt.Sprintf("catalog has no ActionGroup %q", e.key))
	}
	binding := group.Executor.(catalog.MCPBinding)
	offered := make(map[string]catalog.ActionDefinition, len(tools))
	for name, tool := range tools {
		offered[name] = binding.WithPresentation(name, tool.definition)
	}
	actions, err := catalog.ApplyActionProfileOverrides(group, offered)
	if err == nil {
		for name, action := range actions {
			if action.AllowedProfiles != nil {
				err = fmt.Errorf("MCP Action %s cannot be configured with execution profiles", name)
				break
			}
		}
	}
	if err != nil {
		e.retryAt, e.discovered = time.Time{}, now
		e.withdraw(action_servicepb.McpUnavailableReason_MCP_UNAVAILABLE_REASON_INVALID_CATALOG.Enum(), err.Error())
		return
	}
	if e.expiry != nil {
		e.expiry.Stop()
	}
	e.expiry = time.AfterFunc(e.timing.Refresh, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.available && e.discovered == now {
			// A slow periodic refresh may still complete and publish its own fresh result.
			e.withdraw(action_servicepb.McpUnavailableReason_MCP_UNAVAILABLE_REASON_DISCOVERY_FAILED.Enum(), "MCP catalog expired")
		}
	})
	e.actions = actions
	e.available = true
	if e.availableSince.IsZero() {
		e.availableSince = now
	}
	e.forgetStableFailures(now)
	e.state, e.reason, e.detail, e.retryAt, e.discovered = action_servicepb.McpLifecycle_MCP_LIFECYCLE_AVAILABLE, nil, nil, time.Time{}, now
	e.publish()
}

// withdraw takes the group's Actions away, for reason, which detail says more of; a nil reason gives none. Callers
// hold mu.
func (e *Executor) withdraw(reason *action_servicepb.McpUnavailableReason, detail string) {
	if e.expiry != nil {
		e.expiry.Stop()
		e.expiry = nil
	}
	e.forgetStableFailures(time.Now())
	e.actions, e.available, e.availableSince = nil, false, time.Time{}
	e.state, e.reason, e.detail = action_servicepb.McpLifecycle_MCP_LIFECYCLE_DISCONNECTED, reason, nil
	if detail != "" {
		if utf8.RuneCountInString(detail) > detailLimit {
			detail = string([]rune(detail)[:detailLimit])
		}
		e.detail = &detail
	}
	e.publish()
}

// forgetStableFailures forgets the failures before a stay offered long enough to call stable. Callers hold mu.
func (e *Executor) forgetStableFailures(now time.Time) {
	if !e.availableSince.IsZero() && now.Sub(e.availableSince) >= e.timing.Stable {
		e.failures = 0
	}
}

// fail records that a request on s failed: the supervisor replaces s, and while it is current the group is withdrawn
// for reason. It reports whether this is the failure that withdrew the group. Callers hold mu.
func (e *Executor) fail(s *session, reason action_servicepb.McpUnavailableReason, err error) bool {
	first := !s.failed && e.current == s
	s.failed = true
	if first {
		e.withdraw(reason.Enum(), e.describe(err))
	}
	return first
}

// retire replaces the current session: it closes once the Executions pinned to it end, which Timing.Execution bounds.
// go-sdk's Close waits only for the requests in flight; an Execution also holds the session between its requests.
// Callers hold mu.
func (e *Executor) retire() {
	s := e.current
	if s == nil {
		return
	}
	e.current = nil
	e.retiring.Go(func() {
		s.calls.Wait()
		if err := s.client.Close(); err != nil {
			// The SDK's errors can carry the server's address or a credential; the type names the failure.
			slog.Warn("MCP session close failed", "group", e.key, "error_type", fmt.Sprintf("%T", err))
		}
	})
}

// publish writes the group's state to the catalog. Callers hold mu.
func (e *Executor) publish() {
	health := &action_servicepb.McpHealth{
		State: e.state, Reason: e.reason, Detail: e.detail, LastDiscoveryAt: timestamp(e.discovered),
		RetryAt: timestamp(e.retryAt), Failures: int32(e.failures),
	}
	available, actions := e.available, e.actions
	e.groups.Update(e.key, func(g *catalog.Group) {
		g.Available, g.Actions, g.Health = available, actions, health
	})
}

// timestamp is t, or nil for the zero time.
func timestamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

// describe is err for an operator, a lifecycle step's deadline by its bound.
func (e *Executor) describe(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf("no answer within %s", e.timing.Lifecycle)
	}
	return err.Error()
}

// Execute checks the arguments against the supervised catalog, then calls the tool on that
// session. An uncertain outcome is never retried. A tool's error result is its answer.
func (e *Executor) Execute(ctx context.Context, request store.ExecutionRequest, lease *worker.Lease) (store.ExecutionOutcome, error) {
	s := e.pin()
	if s == nil {
		return unavailable(), nil
	}
	defer s.calls.Done()
	bounded, cancel := context.WithTimeout(ctx, e.timing.Execution)
	defer cancel()
	outcome, err := worker.Hold(bounded, lease, func(ctx context.Context) (store.ExecutionOutcome, error) {
		return e.call(ctx, request, lease, s)
	})
	if err != nil && ctx.Err() == nil && errors.Is(bounded.Err(), context.DeadlineExceeded) {
		return store.ExecutionOutcome{}, fmt.Errorf("%w: MCP execution deadline exceeded", worker.ErrOutcomeUnknown)
	}
	return outcome, err
}

// pin is the session an Execution may call on, which then waits for the Execution before it closes; nil while the
// group is not offered.
func (e *Executor) pin() *session {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.current
	if !e.usable(s) {
		return nil
	}
	s.calls.Add(1)
	return s
}

// usable also checks the deadline synchronously in case the expiry callback has not run yet.
// Callers hold mu.
func (e *Executor) usable(s *session) bool {
	return s != nil && e.current == s && !s.failed && e.available && !e.draining && time.Since(e.discovered) < e.timing.Refresh
}

func (e *Executor) call(ctx context.Context, request store.ExecutionRequest, lease *worker.Lease, s *session) (store.ExecutionOutcome, error) {
	name := request.Action.Name
	e.mu.Lock()
	usable := e.usable(s)
	definition, offered := e.actions[name]
	invalidation := e.invalidation
	e.mu.Unlock()
	if !usable {
		return unavailable(), nil
	}
	if !offered {
		return worker.Failed(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "action is no longer offered by the backend"), nil
	}
	if err := (tool{definition: definition}).checkArguments(ctx, request.Arguments); err != nil {
		if ctx.Err() != nil {
			return store.ExecutionOutcome{}, ctx.Err()
		}
		if errors.Is(err, argumentschema.ErrPatternEvaluation) {
			slog.WarnContext(ctx, "MCP action schema pattern could not be evaluated", "group", e.key, "tool", name)
			return worker.Failed(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INTERNAL, "action schema could not be evaluated"), nil
		}
		return worker.Failed(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INCOMPATIBLE_ACTION_SCHEMA, "arguments no longer match the current tool schema"), nil
	}
	// A missed linkage notification must not send a call under a different account.
	// The transport repeats the check when it sets the actual request's bearer.
	if err := s.checkCredential(ctx); err != nil {
		if ctx.Err() != nil {
			return store.ExecutionOutcome{}, ctx.Err()
		}
		e.sessionFailed(s, err)
		return unavailable(), nil
	}
	if err := lease.Renew(ctx); err != nil {
		return store.ExecutionOutcome{}, err
	}
	e.mu.Lock()
	// Validation and lease renewal can block. Allow an unchanged periodic refresh to pass,
	// but never use a schema invalidated or replaced while we waited.
	current, offered := e.actions[name]
	usable = e.usable(s) && e.invalidation == invalidation && offered &&
		current.InputSchemaValidation.GetStatus() == definition.InputSchemaValidation.GetStatus() &&
		bytes.Equal(current.InputSchema, definition.InputSchema)
	e.mu.Unlock()
	if !usable {
		return unavailable(), nil
	}
	result, err := s.client.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: request.Arguments})
	if err != nil {
		if ctx.Err() != nil {
			return store.ExecutionOutcome{}, ctx.Err()
		}
		e.sessionFailed(s, err)
		return store.ExecutionOutcome{}, fmt.Errorf("%w: MCP tools/call transport failure for %s", worker.ErrOutcomeUnknown, name)
	}
	if reportsUnknownOutcome(result) {
		return store.ExecutionOutcome{}, fmt.Errorf("%w: MCP backend reported an unknown execution outcome", worker.ErrOutcomeUnknown)
	}
	stored, err := storedResult(result)
	if err != nil {
		return store.ExecutionOutcome{}, fmt.Errorf("%w: the MCP result cannot be stored (%T)", worker.ErrOutcomeUnknown, err)
	}
	return store.ExecutionOutcome{State: store.ExecutionSucceeded, Result: stored}, nil
}

// sessionFailed withdraws a failed session and wakes the supervisor to replace it.
func (e *Executor) sessionFailed(s *session, err error) {
	e.mu.Lock()
	// A session that never reached availability must go through discovery backoff. Waking
	// here on every failed handshake or initial list would cause a reconnect loop.
	wasAvailable := e.available
	first := e.fail(s, action_servicepb.McpUnavailableReason_MCP_UNAVAILABLE_REASON_SESSION_FAILED, err)
	e.mu.Unlock()
	if first && wasAvailable {
		e.wake()
	}
}

func unavailable() store.ExecutionOutcome {
	return store.ExecutionOutcome{State: store.ExecutionFailed, Error: &action_servicepb.ExecutionError{
		Kind:    action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_MCP_UNAVAILABLE,
		Message: "could not verify the current tool schema or session",
		Detail:  &action_servicepb.ExecutionError_McpUnavailable{McpUnavailable: &action_servicepb.McpUnavailable{}},
	}}
}
