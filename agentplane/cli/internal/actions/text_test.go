package actions

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestActionText(t *testing.T) {
	cancellation, err := cancellationLine(&action_servicepb.CancelActionRequestResponse{
		Outcome: action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_CANCELLED,
		ActionRequest: &action_servicepb.ActionRequest{
			Id: "request-id", Action: &action_servicepb.ActionIdentity{Group: "test-group", Name: "echo"},
			State: action_servicepb.ActionState_ACTION_STATE_CANCELLED, Title: "Stop it",
		},
	})
	if err != nil || cancellation != `CANCELLATION_OUTCOME_CANCELLED  request-id  ACTION_STATE_CANCELLED  test-group/echo  "Stop it"` {
		t.Fatalf("cancellation text = %q, error %v", cancellation, err)
	}
}

func TestActionStateFilterRequiresFullEnumName(t *testing.T) {
	for _, name := range []string{"succeeded", "action_state_succeeded", "ACTION_STATE_UNSPECIFIED", "ACTION_STATE_NOT_A_STATE"} {
		if _, err := actionState(name); err == nil {
			t.Errorf("accepted --state %q", name)
		}
	}
}

func TestSchemaValidationAppearsInActionAndGroupText(t *testing.T) {
	validation := &action_servicepb.InputSchemaValidation{
		Status: action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED,
		Reason: action_servicepb.InputSchemaValidationReason_INPUT_SCHEMA_VALIDATION_REASON_SCHEMA_COMPILE_FAILED,
		Detail: new("Agentplane could not compile this tool's input schema."),
	}
	action := &action_servicepb.Action{Group: "tana", Name: "search_nodes", Description: "Search", InputSchema: &structpb.Struct{}, InputSchemaValidation: validation}
	line, err := actionLine(action)
	if err != nil || !strings.Contains(line, "input schema not enforced") {
		t.Fatalf("missing schema warning: %s, %v", line, err)
	}
}
