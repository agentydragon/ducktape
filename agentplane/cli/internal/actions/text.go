package actions

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func indented(message proto.Message) (string, error) {
	raw, err := invocation.ProtoJSON(message)
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return "", invocation.InvalidResponse("%v", err)
	}
	return out.String(), nil
}

func actionEnumText(value string, prefix string) string {
	return strings.ToLower(strings.TrimPrefix(value, prefix))
}

func actionLine(action *action_servicepb.Action) (string, error) {
	line := invocation.Fields(action.GetGroup()+"/"+action.GetName(), invocation.FirstLine(action.GetDescription()))
	if action.GetProfileMode() == action_servicepb.ActionProfileMode_ACTION_PROFILE_MODE_PROFILED {
		line += "  [profiles: " + strings.Join(action.GetAllowedProfileIds(), ",") + "]"
	}
	if action.GetInputSchemaValidation().GetStatus() == action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED {
		line += "  [input schema not enforced]"
	}
	return line, nil
}

func receiptLine(r *action_servicepb.ActionRequest) (string, error) {
	if _, err := checkedReceipt(r); err != nil {
		return "", err
	}
	state := actionEnumText(r.GetState().String(), "ACTION_STATE_")
	line := invocation.Fields(r.GetId(), state, r.GetAction().GetGroup()+"/"+r.GetAction().GetName(), strconv.Quote(r.GetTitle()))
	if profile := r.GetExecutionProfile(); profile != nil {
		line += "  profile: " + profile.GetId() + " (" + invocation.FirstLine(profile.GetDescription()) + ")"
	}
	if decision := r.GetDecision(); decision != nil {
		var reason *string
		switch decider := decision.GetDecider().(type) {
		case *action_servicepb.Decision_Operator:
			reason = decider.Operator.DecisionNote
		case *action_servicepb.Decision_Policy:
			reason = decider.Policy.ReasonDescription
		}
		if reason != nil {
			line += "  decision: " + strconv.Quote(*reason)
		}
	}
	if execution := r.GetExecution(); execution != nil && execution.GetError() != nil {
		errorJSON, err := invocation.ProtoJSON(execution.GetError())
		if err != nil {
			return "", err
		}
		line += "  error: " + string(errorJSON)
	}
	return line, nil
}

// resultText prints the text blocks of a CallToolResult, and any other result as indented JSON.
func resultText(result *structpb.Value) (string, error) {
	var texts []string
	for _, value := range result.GetStructValue().GetFields()["content"].GetListValue().GetValues() {
		block := value.GetStructValue()
		if block == nil {
			if _, null := value.GetKind().(*structpb.Value_NullValue); null {
				continue
			}
			return indented(result)
		}
		// A malformed text block leaves the whole result visible as JSON.
		for _, key := range []string{"type", "text"} {
			switch block.GetFields()[key].GetKind().(type) {
			case nil, *structpb.Value_NullValue, *structpb.Value_StringValue:
			default:
				return indented(result)
			}
		}
		if block.GetFields()["type"].GetStringValue() == "text" {
			texts = append(texts, block.GetFields()["text"].GetStringValue())
		}
	}
	if len(texts) > 0 {
		return strings.Join(texts, "\n"), nil
	}
	return indented(result)
}

func eventLine(event *action_servicepb.ActionEvent) (string, error) {
	line := invocation.Fields(strconv.Itoa(int(event.GetSequence())), actionEnumText(event.GetState().String(), "ACTION_STATE_"))
	if event.GetAt() != nil {
		if err := event.GetAt().CheckValid(); err != nil {
			return "", invocation.InvalidResponse("at: %v", err)
		}
		line += "  " + event.GetAt().AsTime().Format("2006-01-02T15:04:05.999999999Z07:00")
	}
	if event.GetActor() != nil {
		actor, err := invocation.ProtoJSON(event.GetActor())
		if err != nil {
			return "", err
		}
		line += "  actor " + string(actor)
	}
	return line, nil
}

func cancellationLine(cancellation *action_servicepb.CancelActionRequestResponse) (string, error) {
	requestLine, err := receiptLine(cancellation.GetActionRequest())
	if err != nil {
		return "", err
	}
	outcome := actionEnumText(cancellation.GetOutcome().String(), "CANCELLATION_OUTCOME_")
	return invocation.Fields(outcome, requestLine), nil
}
