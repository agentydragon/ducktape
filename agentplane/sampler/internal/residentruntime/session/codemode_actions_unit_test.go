package session

import (
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestSelectedActionContractReportsValidationStatus(t *testing.T) {
	for _, want := range []struct {
		validation *pb.InputSchemaValidation
		status     string
	}{
		{nil, "unspecified"},
		{&pb.InputSchemaValidation{Status: pb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_ENFORCED}, "enforced"},
		{&pb.InputSchemaValidation{Status: pb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED}, "not_enforced"},
	} {
		t.Run(want.status, func(t *testing.T) {
			action := &pb.Action{Name: "search_nodes", InputSchema: &structpb.Struct{}, InputSchemaValidation: want.validation}
			got, err := toolDefinition("fixture", action, nil, false)
			if err != nil || got.Action == nil || got.Action.InputSchemaValidation != want.status {
				t.Fatalf("selected Action = %+v, err = %v; want %q", got.Action, err, want.status)
			}
		})
	}
}
