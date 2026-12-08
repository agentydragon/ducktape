package session

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionresult"
	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
)

func (r *CodeMode) hostTools(ctx context.Context) ([]protocol.CodeToolDefinition, error) {
	var definitions []protocol.CodeToolDefinition
	if r.executor != nil {
		var err error
		definitions, err = toolcontract.HostToolDefinitions(toolcontract.Definitions())
		if err != nil {
			return nil, err
		}
	}
	if r.actions != nil {
		groups, err := r.actions.Catalog(ctx)
		if err != nil {
			return nil, err
		}
		profilesByID := map[string]*pb.ExecutionProfile{}
		if catalogHasAllowedProfiles(groups) {
			profiles, err := r.actions.ExecutionProfiles(ctx)
			if err != nil {
				return nil, err
			}
			for _, profile := range profiles {
				if profile != nil && profile.GetId() != "" {
					profilesByID[profile.GetId()] = profile
				}
			}
		}
		for _, group := range groups {
			for _, action := range group.GetActions() {
				definition, err := hostActionDefinition(group.GetKey(), action, profilesByID)
				if err != nil {
					return nil, err
				}
				definitions = append(definitions, definition)
			}
		}
	}
	names := make(map[string]bool, len(definitions))
	for _, definition := range definitions {
		if names[definition.Name] {
			return nil, fmt.Errorf("code-mode catalog has duplicate tool identifier %q", definition.Name)
		}
		names[definition.Name] = true
	}
	slices.SortFunc(definitions, func(a, b protocol.CodeToolDefinition) int { return strings.Compare(a.Name, b.Name) })
	return definitions, nil
}

// hostActionDefinition makes the absence of Agentplane's tool-schema validation visible in ALL_TOOLS.
func hostActionDefinition(namespace string, action *pb.Action, profiles map[string]*pb.ExecutionProfile) (protocol.CodeToolDefinition, error) {
	schema := action.GetInputSchema().AsMap()
	description := action.GetDescription()
	if len(action.GetAllowedProfileIds()) != 0 {
		schema = profiledActionSchema(schema, action.GetAllowedProfileIds())
		description += profileDescription(action.GetAllowedProfileIds(), profiles)
	}
	if action.GetInputSchemaValidation().GetStatus() == pb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED {
		description += "\n\nWarning: Agentplane does not validate arguments against this tool's input schema."
	}
	encodedSchema, err := json.Marshal(schema)
	if err != nil {
		return protocol.CodeToolDefinition{}, fmt.Errorf("Action %s/%s input schema: %w", namespace, action.GetName(), err)
	}
	return toolcontract.HostActionDefinition(namespace+"__"+action.GetName(), protocol.ToolName{Name: action.GetName(), Namespace: &namespace}, description, encodedSchema)
}

func catalogHasAllowedProfiles(groups []*pb.ActionGroup) bool {
	for _, group := range groups {
		for _, action := range group.GetActions() {
			if len(action.GetAllowedProfileIds()) != 0 {
				return true
			}
		}
	}
	return false
}

func profiledActionSchema(actionSchema map[string]any, allowedProfileIDs []string) map[string]any {
	wrapped := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"arguments": actionSchema,
			"execution_profile_id": map[string]any{
				"type": "string", "enum": allowedProfileIDs,
				"description": "Action Service execution profile ID. This is submission metadata, not an Action argument.",
			},
		},
		"required":             []string{"arguments"},
		"additionalProperties": false,
	}
	if len(allowedProfileIDs) > 1 {
		wrapped["required"] = []string{"arguments", "execution_profile_id"}
	}
	// Preserve Action schema definitions at the wrapper's root. A nested #/$defs/... reference
	// keeps its meaning only when the definitions remain at the same document root.
	for _, keyword := range []string{"$defs", "definitions", "$schema"} {
		if value, present := actionSchema[keyword]; present {
			wrapped[keyword] = value
		}
	}
	return wrapped
}

func profileDescription(allowedProfileIDs []string, profiles map[string]*pb.ExecutionProfile) string {
	var description strings.Builder
	description.WriteString("\n\nThis profiled Action takes {arguments, execution_profile_id}. Put the normal Action input inside arguments; choose an allowed profile ID for execution_profile_id. The profile ID is not passed as an Action argument. The Action Service resolves a missing ID when only one profile is allowed and rejects a missing or disallowed choice otherwise.\n\nAllowed execution profiles:")
	for _, id := range allowedProfileIDs {
		profile := profiles[id]
		if profile == nil {
			fmt.Fprintf(&description, "\n- %s: profile details are unavailable from the current catalog.", id)
			continue
		}
		operatorDecision := "Action policy may approve automatically; otherwise an operator must approve."
		if profile.GetRequiresOperatorDecision() {
			operatorDecision = "Always requires an operator decision."
		}
		fmt.Fprintf(&description, "\n- %s (%s): %s Operator decision: %s", profile.GetId(), profile.GetTitle(), profile.GetDescription(), operatorDecision)
	}
	return description.String()
}

type profiledActionInput struct {
	Arguments          json.RawMessage `json:"arguments"`
	ExecutionProfileID json.RawMessage `json:"execution_profile_id"`
}

func actionSubmission(action *pb.Action, input json.RawMessage) (*structpb.Struct, *string, error) {
	if len(action.GetAllowedProfileIds()) == 0 {
		arguments := new(structpb.Struct)
		if err := protojson.Unmarshal(input, arguments); err != nil {
			return nil, nil, fmt.Errorf("Action arguments must be a JSON object: %w", err)
		}
		return arguments, nil, nil
	}
	trimmedInput := bytes.TrimSpace(input)
	if len(trimmedInput) == 0 || trimmedInput[0] != '{' {
		return nil, nil, fmt.Errorf("profiled Action input must be an object containing arguments and execution_profile_id")
	}
	var parsed profiledActionInput
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&parsed); err != nil {
		return nil, nil, fmt.Errorf("profiled Action input is invalid: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, nil, fmt.Errorf("profiled Action input has trailing JSON")
		}
		return nil, nil, fmt.Errorf("profiled Action input is invalid: %w", err)
	}
	if len(parsed.Arguments) == 0 || string(parsed.Arguments) == "null" {
		return nil, nil, fmt.Errorf("profiled Action input requires an arguments object")
	}
	var profileID *string
	if len(parsed.ExecutionProfileID) != 0 {
		if string(parsed.ExecutionProfileID) == "null" {
			return nil, nil, fmt.Errorf("execution_profile_id must be a string when supplied")
		}
		var value string
		if err := json.Unmarshal(parsed.ExecutionProfileID, &value); err != nil {
			return nil, nil, fmt.Errorf("execution_profile_id must be a string when supplied: %w", err)
		}
		profileID = &value
	}
	arguments := new(structpb.Struct)
	if err := protojson.Unmarshal(parsed.Arguments, arguments); err != nil {
		return nil, nil, fmt.Errorf("Action arguments must be a JSON object: %w", err)
	}
	return arguments, profileID, nil
}

func (r *CodeMode) invokeAction(ctx context.Context, intent string, invocation codemode.ToolInvocation) (codemode.DelegateResult, codemode.DelegateResult, error) {
	var empty codemode.DelegateResult
	reject := func(message string) (codemode.DelegateResult, codemode.DelegateResult, error) {
		if err := r.store.FinishNested(ctx, r.owner, intent, map[string]any{"error": message}); err != nil {
			return empty, empty, err
		}
		reply := codemode.DelegateResult{Status: "error", Message: message}
		return reply, reply, nil
	}
	if r.actions == nil {
		return reject("Actions are not configured")
	}
	groups, err := r.actions.Catalog(ctx)
	if err != nil {
		return reject("Action discovery failed: " + err.Error())
	}
	kind := pb.ExecutorKind_EXECUTOR_KIND_UNSPECIFIED
	var action *pb.Action
	for _, group := range groups {
		if group.GetKey() != *invocation.ToolName.Namespace {
			continue
		}
		for _, candidate := range group.GetActions() {
			if candidate.GetName() == invocation.ToolName.Name {
				action = candidate
				kind = group.GetExecutorKind()
				break
			}
		}
		break
	}
	if action == nil || kind == pb.ExecutorKind_EXECUTOR_KIND_UNSPECIFIED {
		return reject("Action is not in the current catalog")
	}
	arguments, profileID, err := actionSubmission(action, invocation.Input)
	if err != nil {
		return reject("Invalid Action input: " + err.Error())
	}
	// RecordNested committed this key before any submission. A lost response is recovered
	// by that exact key; neither approval waits nor transport failures submit another Action.
	title := []rune("Run " + *invocation.ToolName.Namespace + "/" + invocation.ToolName.Name)
	if len(title) > 60 {
		title = title[:60]
	}
	submission := &pb.SubmitActionRequestRequest{
		IdempotencyKey:     intent,
		Action:             &pb.ActionIdentity{Group: *invocation.ToolName.Namespace, Name: invocation.ToolName.Name},
		Arguments:          arguments,
		Title:              string(title),
		ExecutionProfileId: profileID,
	}
	receipt, submitErr := r.actions.Submit(ctx, submission)
	if submitErr != nil {
		receipt, err = r.actions.Recover(ctx, intent)
		if err != nil {
			if status.Code(err) == codes.NotFound {
				switch status.Code(submitErr) {
				case codes.InvalidArgument, codes.Unauthenticated, codes.PermissionDenied, codes.NotFound, codes.FailedPrecondition:
					return reject(submitErr.Error())
				}
			}
			return empty, empty, &protocol.UnknownEffectError{Reason: fmt.Sprintf("Action submission under idempotency key %s has no confirmed receipt: %v", intent, submitErr)}
		}
	}
	if err := r.recordActionReceipt(ctx, intent, receipt); err != nil {
		return empty, empty, err
	}
	receipt, err = r.actions.Await(ctx, receipt.GetId())
	if err != nil {
		return empty, empty, err
	}
	if err := r.recordActionReceipt(ctx, intent, receipt); err != nil {
		return empty, empty, err
	}
	result, err := actionresult.Result(receipt, kind, 0)
	if err != nil {
		return empty, empty, err
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return empty, empty, err
	}
	if err := r.store.FinishNested(ctx, r.owner, intent, json.RawMessage(encoded)); err != nil {
		return empty, empty, err
	}
	reply := codemode.DelegateResult{Status: "ok", Value: &codemode.ToolResult{Type: "tool/result", Result: encoded}}
	return reply, reply, nil
}

func (r *CodeMode) recordActionReceipt(ctx context.Context, intent string, receipt *pb.ActionRequest) error {
	encoded, err := protojson.Marshal(receipt)
	if err != nil {
		return err
	}
	return r.store.ProtocolEvent(ctx, r.owner, intent, eventpb.ExecutionProgress_KIND_TOOL, eventpb.ExecutionProgress_PHASE_DISPATCH,
		map[string]any{"idempotency_key": intent, "action_receipt": json.RawMessage(encoded)})
}
