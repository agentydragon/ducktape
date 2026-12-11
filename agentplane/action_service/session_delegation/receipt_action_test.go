package sessiondelegation

import (
	"encoding/json"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/session_delegation/contract"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// TestQueuedDispatchFactsSurviveTheDirectRead covers recovery from an uncertain submit: the Dispatcher
// receipt keeps the delivery blocker and wake assessment that explain why the command is still queued.
func TestQueuedDispatchFactsSurviveTheDirectRead(t *testing.T) {
	backend := &delegatedBackend{testing: t, lookup: &dispatcherpb.Dispatch{
		CommandId: testCommandID, SessionId: testSessionID, Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT,
		State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
		DeliveryBlocker: &environmentpb.DeliveryBlocker{
			Kind: environmentpb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_ENVIRONMENT_SUSPENDED,
		},
		WakeAssessment: &environmentpb.WakeAssessment{
			State:      environmentpb.WakeState_WAKE_STATE_DENIED,
			Reason:     environmentpb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED,
			ObservedAt: timestamppb.Now(),
		},
	}}
	executor := newDelegatedExecutor(t, backend)
	outcome, err := executor.attempt(t.Context(), requestFor(contract.ActionGetDispatch, map[string]any{"command_id": testCommandID}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	var result struct {
		Dispatch struct {
			State           string `json:"state"`
			DeliveryBlocker struct {
				Kind string `json:"kind"`
			} `json:"delivery_blocker"`
			WakeAssessment struct {
				State  string `json:"state"`
				Reason string `json:"reason"`
			} `json:"wake_assessment"`
		} `json:"dispatch"`
	}
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Dispatch.State != dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER.String() ||
		result.Dispatch.DeliveryBlocker.Kind != environmentpb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_ENVIRONMENT_SUSPENDED.String() ||
		result.Dispatch.WakeAssessment.State != environmentpb.WakeState_WAKE_STATE_DENIED.String() ||
		result.Dispatch.WakeAssessment.Reason != environmentpb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED.String() {
		t.Fatalf("the Dispatcher read lost queued wake facts: %+v", result.Dispatch)
	}
}
