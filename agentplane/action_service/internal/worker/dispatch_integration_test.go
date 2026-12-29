package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/dispatchtest"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestAnAllowedRequestRunsOnceAndItsOutcomeIsRecorded(t *testing.T) {
	f := newFixture(t)
	// Allowed before the worker listens, so only its first read finds it.
	first := f.allowed(t, "first")
	e := &executor{step: succeed}
	run(t, f.Store, e, testTiming(), f.dispatches(t))
	f.Await(t, first, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)

	// Allowed once the worker waits, so only the dispatch notification wakes it.
	second := f.allowed(t, "second")
	got := f.Await(t, second, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	jsonassert.SameValue(t, got.Execution.Result, echoed)
	if ran := e.ran(); !slices.Equal(ran, []uuid.UUID{first, second}) {
		t.Errorf("ran %v, want %v", ran, []uuid.UUID{first, second})
	}
	e.mu.Lock()
	payload := e.runs[1]
	e.mu.Unlock()
	if recorded, _ := payload.Caller.(store.ServiceAccountCaller); payload.Action != actionIdentity || recorded.Account != dispatchtest.Caller.Account {
		t.Errorf("the executor ran %+v", payload)
	}
	jsonassert.SameValue(t, payload.Arguments, json.RawMessage(`{"key": "second"}`))
	events, err := f.Store.Events(t.Context(), second, dispatchtest.Operator, store.EventsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	want := []action_servicepb.ActionState{
		action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING, action_servicepb.ActionState_ACTION_STATE_ALLOWED, action_servicepb.ActionState_ACTION_STATE_DISPATCHING, action_servicepb.ActionState_ACTION_STATE_RUNNING, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED,
	}
	if states := eventStates(events); !slices.Equal(states, want) {
		t.Errorf("events %v, want %v", states, want)
	}
}

func TestStoredProfileFieldsRemainReadableWithoutDispatchingUnknownModes(t *testing.T) {
	f := newFixture(t)
	known := f.allowed(t, "known-profile-mode")
	future := f.allowed(t, "future-profile-mode")
	for id, mode := range map[uuid.UUID]action_servicepb.ExecutionProfileMode{
		known: action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY, future: 99,
	} {
		stored, err := proto.Marshal(&action_servicepb.ExecutionProfile{Id: "stored-profile", Mode: mode, Description: "Reviewed authority"})
		if err != nil {
			t.Fatal(err)
		}
		// A field a newer release added.
		stored = protowire.AppendString(protowire.AppendTag(stored, 99, protowire.BytesType), "from a newer release")
		if _, err := f.db.ExecContext(t.Context(), `UPDATE action_request SET execution_profile_proto = $2 WHERE id = $1`, id, stored); err != nil {
			t.Fatal(err)
		}
	}

	e := &executor{step: succeed}
	run(t, f.Store, e, testTiming(), f.dispatches(t))
	accepted := f.Await(t, known, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	if got := accepted.ExecutionProfile.Proto(); got.GetMode() != action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY {
		t.Fatalf("known mode with additive field = %v", got)
	}
	refused := f.Await(t, future, action_servicepb.ActionState_ACTION_STATE_FAILED)
	if got := refused.ExecutionProfile.Proto(); got.GetMode() != action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_UNSPECIFIED || got.GetId() != "stored-profile" {
		t.Fatalf("future profile receipt = %v", got)
	}
	if got := dispatchtest.ErrorKind(t, refused); got != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED {
		t.Fatalf("future profile error = %s", got)
	}
	if ran := e.ran(); !slices.Equal(ran, []uuid.UUID{known}) {
		t.Fatalf("ran %v, want only %s", ran, known)
	}
}

func eventStates(events []store.Event) []action_servicepb.ActionState {
	states := make([]action_servicepb.ActionState, len(events))
	for i, event := range events {
		states[i] = event.State
	}
	return states
}

func TestEveryWakeupRereadsEveryPendingRequest(t *testing.T) {
	f := newFixture(t)
	wakeups := make(chan struct{}, 1)
	e := &executor{step: succeed}
	run(t, f.Store, e, testTiming(), wakeups)
	seen := f.allowed(t, "seen")
	wakeups <- struct{}{}
	// Whichever read found it, the wakeup was spent on it: the worker reads again only on the next.
	f.Await(t, seen, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)

	lost := f.allowed(t, "lost")
	woken := f.allowed(t, "woken")
	wakeups <- struct{}{}
	f.Await(t, lost, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	f.Await(t, woken, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	if ran := e.ran(); len(ran) != 3 || !slices.Contains(ran, lost) || !slices.Contains(ran, woken) {
		t.Errorf("ran %v", ran)
	}
}

func TestAFailedClaimIsRetriedWithoutAnotherWakeup(t *testing.T) {
	f := newFixture(t)
	id := f.allowed(t, "retried")
	release := f.lock(t, lockRequest, id)

	// The worker's own connections give up on a lock after a moment, so its claim fails while the request is held.
	impatient, err := url.Parse(f.url)
	if err != nil {
		t.Fatal(err)
	}
	query := impatient.Query()
	query.Set("lock_timeout", "100ms")
	impatient.RawQuery = query.Encode()
	db := postgres.Open(t, impatient.String())
	run(t, store.New(db), &executor{step: succeed}, testTiming(), nil)

	f.awaitCount(t, 1, lockWaiters)
	f.awaitCount(t, 0, lockWaiters)
	release()
	f.Await(t, id, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
}

func TestAnExecutionWaitsForItsExecutorToBeReady(t *testing.T) {
	f := newFixture(t)
	id := f.allowed(t, "parked")
	wakeups := make(chan struct{}, 1)
	e := &executor{step: succeed}
	e.unready.Store(true)
	r := run(t, f.Store, e, testTiming(), wakeups)
	eventually.Within(t, dispatchtest.AwaitBound, func() (bool, string) { return e.routed.Load() > 0, "the worker never routed the request" })
	r.awaitIdle(t)
	if got := f.Get(t, id); got.State != action_servicepb.ActionState_ACTION_STATE_ALLOWED || !slices.Equal(f.pending(t), []uuid.UUID{id}) {
		t.Fatalf("a request whose executor is not ready is %s", got.State)
	}

	e.unready.Store(false)
	wakeups <- struct{}{}
	f.Await(t, id, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
}

// The wakeup that says the Executor is ready can come while a dispatch that found it unready is still under way.
func TestAWakeupDuringADispatchRunsTheRequestOnceTheDispatchEnds(t *testing.T) {
	f := newFixture(t)
	parked := f.allowed(t, "parked")
	e := &executor{step: succeed}
	e.unready.Store(true)
	held := &heldRoute{executor: e, routing: make(chan struct{}), resume: make(chan struct{})}
	wakeups := make(chan struct{}, 1)
	run(t, f.Store, held, testTiming(), wakeups)
	<-held.routing

	e.unready.Store(false)
	probe := f.allowed(t, "probe")
	wakeups <- struct{}{}
	// The read after the wakeup found parked under way, then started the younger probe.
	f.Await(t, probe, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
	close(held.resume)
	f.Await(t, parked, action_servicepb.ActionState_ACTION_STATE_SUCCEEDED)
}

// heldRoute routes like its executor, but holds the first Route until resume closes, answering as things stood when
// it was called. It signals routing when the first Route is called.
type heldRoute struct {
	*executor
	routing, resume chan struct{}
	calls           atomic.Int64
}

func (h *heldRoute) Route(action store.ActionIdentity) (Executor, bool) {
	executor, ready := h.executor.Route(action)
	if h.calls.Add(1) == 1 {
		close(h.routing)
		<-h.resume
	}
	return executor, ready
}

// unrouted is a deployment with no Executor for any Action.
type unrouted struct{}

func (unrouted) Route(store.ActionIdentity) (Executor, bool) { return nil, false }

func TestAnActionNoExecutorRunsFailsOnceStarted(t *testing.T) {
	f := newFixture(t)
	id := f.allowed(t, "unsupported")
	run(t, f.Store, unrouted{}, testTiming(), nil)
	got := f.Await(t, id, action_servicepb.ActionState_ACTION_STATE_FAILED)
	if kind := dispatchtest.ErrorKind(t, got); kind != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INTERNAL {
		t.Errorf("kind %v", kind)
	}
	events, err := f.Store.Events(t.Context(), id, dispatchtest.Operator, store.EventsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	// The Execution crossed the no-replay boundary before its Executor was resolved.
	if !slices.Contains(eventStates(events), action_servicepb.ActionState_ACTION_STATE_RUNNING) {
		t.Errorf("events %v", eventStates(events))
	}
}

type testError struct{}

func (*testError) Error() string { return "test error with request material" }

func TestWhatTheExecutorAnswersIsWhatTheExecutionRecords(t *testing.T) {
	described := &action_servicepb.ExecutionError{Kind: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, Message: "test message"}
	for name, test := range map[string]struct {
		answer func() (store.ExecutionOutcome, error)
		state  action_servicepb.ActionState
		kind   action_servicepb.ExecutionErrorKind
	}{
		"a described failure": {
			answer: func() (store.ExecutionOutcome, error) {
				return store.ExecutionOutcome{State: store.ExecutionFailed, Error: described}, nil
			},
			state: action_servicepb.ActionState_ACTION_STATE_FAILED, kind: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS,
		},
		"an error, as internal": {
			answer: func() (store.ExecutionOutcome, error) { return store.ExecutionOutcome{}, &testError{} },
			state:  action_servicepb.ActionState_ACTION_STATE_FAILED, kind: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INTERNAL,
		},
		"an unknown outcome": {
			answer: func() (store.ExecutionOutcome, error) {
				return store.ExecutionOutcome{}, fmt.Errorf("test backend timed out: %w", ErrOutcomeUnknown)
			},
			state: action_servicepb.ActionState_ACTION_STATE_EXECUTION_UNKNOWN, kind: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_EXECUTION_OUTCOME_UNKNOWN,
		},
		"an invalid outcome": {
			answer: func() (store.ExecutionOutcome, error) {
				return store.ExecutionOutcome{State: store.ExecutionRunning}, nil
			},
			state: action_servicepb.ActionState_ACTION_STATE_FAILED, kind: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INTERNAL,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			id := f.allowed(t, "answered")
			step := func(context.Context, store.ExecutionRequest, *Lease) (store.ExecutionOutcome, error) {
				return test.answer()
			}
			run(t, f.Store, &executor{step: step}, testTiming(), nil)
			got := f.Await(t, id, test.state)
			if kind := dispatchtest.ErrorKind(t, got); kind != test.kind {
				t.Errorf("kind %v, want %v", kind, test.kind)
			}
		})
	}
}
