package mcpexec

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/dispatchtest"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/migrations"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"

	"github.com/google/uuid"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	// The stdio tests run this binary as their MCP server.
	if os.Getenv(stdioServerVariable) != "" {
		serveStdio()
		return
	}
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &integrationDatabase))
}

const testGroup = "test-group"

func mcpGroup(t *testing.T, config string) *catalog.Catalog {
	t.Helper()
	return mcpGroupWithSettings(t, "config", config)
}

func mcpGroupWithSettings(t *testing.T, field, config string) *catalog.Catalog {
	t.Helper()
	document := `{"` + testGroup + `": {"title": "t", "description": "d",
		"executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e", "` + field + `": ` + config + `}}}`
	settings, err := settingstest.ActionGroups(document, nil)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := catalog.New(settings.GetActionGroups(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return groups
}

// httpConfig is the config of a streamable HTTP server at url that takes no credential.
func httpConfig(url string) string {
	return `{"transport": "streamable-http", "url": "` + url + `", "auth": "none"}`
}

func group(t *testing.T, groups *catalog.Catalog) *catalog.Group {
	t.Helper()
	for key, g := range groups.Groups() {
		if key == testGroup {
			return g
		}
	}
	t.Fatal("the catalog holds no test group")
	return nil
}

// awaitGroup waits until the test group satisfies condition, and returns it as it is then.
func awaitGroup(t *testing.T, groups *catalog.Catalog, condition func(*catalog.Group) bool) *catalog.Group {
	t.Helper()
	deadline := time.After(dispatchtest.AwaitBound)
	for {
		changed := groups.Changed()
		g := group(t, groups)
		if condition(g) {
			return g
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("the group never reached the state awaited: available %t with %d Actions, health %v",
				g.Available, len(g.Actions), g.Health)
		}
	}
}

// offering is whether the group is available with exactly the Actions names.
func offering(names ...string) func(*catalog.Group) bool {
	return func(g *catalog.Group) bool {
		if !g.Available || len(g.Actions) != len(names) {
			return false
		}
		for _, name := range names {
			if _, offered := g.Actions[name]; !offered {
				return false
			}
		}
		return true
	}
}

// unavailableFor is whether the group is unavailable for reason, with a detail that satisfies detail.
func unavailableFor(reason action_servicepb.McpUnavailableReason, detail func(string) bool) func(*catalog.Group) bool {
	return func(g *catalog.Group) bool {
		h := g.Health
		return !g.Available && h.Reason != nil && *h.Reason == reason && h.Detail != nil && detail(*h.Detail)
	}
}

// unavailableAndRetryingFor waits until an unavailable group's retry metadata has been published too.
func unavailableAndRetryingFor(reason action_servicepb.McpUnavailableReason, detail func(string) bool) func(*catalog.Group) bool {
	unavailable := unavailableFor(reason, detail)
	return func(g *catalog.Group) bool {
		return unavailable(g) && g.Health.RetryAt != nil && g.Health.Failures > 0
	}
}

func anyDetail(string) bool { return true }

// executorTiming is DefaultTiming with a shorter lifecycle bound, so that a test of a step that never answers ends
// sooner.
func executorTiming() Timing {
	timing := DefaultTiming()
	timing.Lifecycle = 5 * time.Second
	return timing
}

// supervised is an Executor whose Run a test started. The test's cleanup stops it and waits for it.
type supervised struct {
	*Executor
	dispatchtest.Running
}

func supervise(t *testing.T, groups *catalog.Catalog, linkages Linkages, timing Timing) supervised {
	t.Helper()
	binding := group(t, groups).Executor.(catalog.MCPBinding)
	executor, err := New(groups, testGroup, binding, linkages, timing, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return supervised{Executor: executor, Running: dispatchtest.Start(t, "executor", executor.Run)}
}

// fixture is a database of the test's own and the store over it.
type fixture struct {
	dispatchtest.Requests
	db         *sql.DB
	dispatches <-chan struct{}
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	url := integrationDatabase.Clone(t)
	db := postgres.Open(t, url)
	signals := testwakeups.ListenWakeups(t, url, store.UpdatesChannel, store.DispatchChannel)
	return fixture{
		db: db, dispatches: signals[store.DispatchChannel],
		Requests: dispatchtest.Requests{Store: store.New(db), Updates: signals[store.UpdatesChannel]},
	}
}

// router routes the test group's Actions to its Executor as the service does: one the catalog does not offer now
// waits for it while the group is unavailable.
type router struct {
	groups   *catalog.Catalog
	executor *Executor
}

func (r router) Route(action store.ActionIdentity) (worker.Executor, bool) {
	switch _, _, err := r.groups.Resolve(context.Background(), action.Group, action.Name); {
	case errors.Is(err, catalog.ErrUnavailable):
		return r.executor, false
	case err != nil:
		return nil, false
	}
	return r.executor, true
}

// workerTiming is worker.DefaultTiming with a sweep and an executor heartbeat a test can wait for, and a drain that
// does not hold up a test's cleanup.
func workerTiming() worker.Timing {
	timing := worker.DefaultTiming()
	timing.Sweep = 20 * time.Millisecond
	timing.ExecutorHeartbeat = 20 * time.Millisecond
	timing.Drain = time.Second
	return timing
}

// work runs a dispatch worker that runs the test group's Executions on executor, woken by the store's dispatches.
func (f fixture) work(t *testing.T, groups *catalog.Catalog, executor *Executor, timing worker.Timing) dispatchtest.Running {
	t.Helper()
	w, err := worker.New(f.Store, router{groups: groups, executor: executor}, timing)
	if err != nil {
		t.Fatal(err)
	}
	return dispatchtest.Start(t, "worker", func(ctx context.Context) { w.Run(ctx, f.dispatches) })
}

// allowed is a request for the test group's Action an operator allowed, so its Execution awaits dispatch.
func (f fixture) allowed(t *testing.T, action, arguments string) uuid.UUID {
	t.Helper()
	key := uuid.NewString()
	return f.SubmitAndAllow(t, dispatchtest.Caller, store.ActionRequestInput{
		IdempotencyKey: key, Action: store.ActionIdentity{Group: testGroup, Name: action},
		Arguments: json.RawMessage(arguments), Title: "test title",
	})
}

// gate holds a tool call until the test releases it, or until the call's context ends. A test opens its gates
// before it returns, with defer: the upstream cannot close while a tool call is held, and the test's cleanups close
// it.
type gate struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func newGate() *gate {
	return &gate{started: make(chan struct{}, 16), release: make(chan struct{})}
}

func (g *gate) open() { g.once.Do(func() { close(g.release) }) }

// hold waits for the release, and reports whether it came before ctx ended.
func (g *gate) hold(ctx context.Context) bool {
	g.started <- struct{}{}
	select {
	case <-g.release:
		return true
	case <-ctx.Done():
		return false
	}
}

func (g *gate) awaitStarted(t *testing.T) {
	t.Helper()
	channeltest.ReceiveWithin(t, dispatchtest.AwaitBound, g.started, "gate notification")
}
