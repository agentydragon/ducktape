// Package executortest checks the outcomes of Action executor attempts.
package executortest

import (
	"encoding/json"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
)

// Attempt is how one attempt ended.
type Attempt struct {
	T       *testing.T
	Outcome store.ExecutionOutcome
	Err     error
}

// Result is the result of an attempt that succeeded.
func Result[T any](a Attempt) T {
	a.T.Helper()
	if a.Err != nil || a.Outcome.State != store.ExecutionSucceeded {
		a.T.Fatalf("attempt = %s %s, %v; want it to succeed", a.Outcome.State, a.Outcome.Error, a.Err)
	}
	var result T
	if err := json.Unmarshal(a.Outcome.Result, &result); err != nil {
		a.T.Fatal(err)
	}
	return result
}

// Failure is the kind of an attempt that failed with a reason the caller can act on.
func (a Attempt) Failure() action_servicepb.ExecutionErrorKind {
	a.T.Helper()
	if a.Err != nil || a.Outcome.State != store.ExecutionFailed {
		a.T.Fatalf("attempt = %s %s, %v; want it to fail", a.Outcome.State, a.Outcome.Result, a.Err)
	}
	return a.Outcome.Error.GetKind()
}
