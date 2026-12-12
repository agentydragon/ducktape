// Package dispatchtest submits and observes Action requests in dispatch integration tests.
package dispatchtest

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/google/uuid"
)

// AwaitBound limits waits for an event or worker shutdown.
const AwaitBound = 30 * time.Second

var (
	Caller   = store.CallerPrincipal{Account: store.ServiceAccount{Namespace: "test-namespace", Name: "test-caller"}, ServiceAccountUID: "test-caller-uid"}
	Operator = store.OperatorPrincipal{Issuer: "https://issuer.test.example", Subject: "test-operator"}
)

// Requests observes the store through its committed Event notifications.
type Requests struct {
	Store   *store.Store
	Updates <-chan struct{}
}

// SubmitAndAllow submits a request and records an operator decision so an executor can claim it.
func (f Requests) SubmitAndAllow(t *testing.T, caller store.Owner, input store.ActionRequestInput) uuid.UUID {
	t.Helper()
	pending, err := f.Store.Submit(t.Context(), caller, input, store.Admission{RequestID: uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.Store.Decide(t.Context(), pending.ID, store.DecisionInput{
		Verdict: store.VerdictAllow, ExpectedVersion: pending.Version, IdempotencyKey: "allow-" + input.IdempotencyKey,
	}, Operator); err != nil {
		t.Fatal(err)
	}
	return pending.ID
}

// Get reads the request as the operator.
func (f Requests) Get(t *testing.T, id uuid.UUID) store.ActionRequest {
	t.Helper()
	request, err := f.Store.Get(t.Context(), id, Operator)
	if err != nil {
		t.Fatal(err)
	}
	return request
}

// AwaitRequest waits until the request satisfies condition, and returns it.
func (f Requests) AwaitRequest(t *testing.T, id uuid.UUID, want string, condition func(store.ActionRequest) bool) store.ActionRequest {
	t.Helper()
	deadline := time.After(AwaitBound)
	for {
		request := f.Get(t, id)
		if condition(request) {
			return request
		}
		select {
		case <-f.Updates:
		case <-deadline:
			t.Fatalf("request %s is %s, want %s", id, request.State, want)
		}
	}
}

// Await waits until the request is in state, and returns it.
func (f Requests) Await(t *testing.T, id uuid.UUID, state action_servicepb.ActionState) store.ActionRequest {
	t.Helper()
	return f.AwaitRequest(t, id, state.String(), func(request store.ActionRequest) bool { return request.State == state })
}

// ErrorKind is the kind of an Execution's error.
func ErrorKind(t *testing.T, request store.ActionRequest) action_servicepb.ExecutionErrorKind {
	t.Helper()
	if request.Execution == nil || request.Execution.Error == nil {
		t.Fatalf("execution %+v has no error", request.Execution)
	}
	return request.Execution.Error.GetKind()
}
