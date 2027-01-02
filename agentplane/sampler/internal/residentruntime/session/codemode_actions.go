package session

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionresult"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
)

const receiptTool = "get_action_request"

const processHelperDescription = `JavaScript helper for these Process RPCs:
- Use the global processes object, for example: await processes.run("pwd", {environmentUid, cwd, deadline: Date.now() + 5000}). run and start take a shell string or argv, an absolute path cwd, and optional pipeStdin and idleTimeout (ProtoJSON duration, defaults to the Environment's maximum).
- await processes.start(command, options) returns {handle, output} with the first page. await processes.poll(handle) reads one page without waiting. await processes.collect(handle, {deadline}) reads until output.closed && !output.more or the deadline (Unix milliseconds). Use the latest returned handle. Its offset and output.next_offset count original bytes across both streams, not characters. Output keeps stdout and stderr separate and reports evicted bytes in skipped_bytes.
- run collects the first page too, releases a fully drained process and returns handle: null. At the deadline it returns partial output and a handle to resume, even if the process has exited with unread output. The deadline bounds the wait requested from the executor, not transport latency. await processes.write(handle, text, {closeStdin: true}) writes to a process started with pipeStdin. Use the raw RPCs to signal, terminate or release a process yourself. If collection or release throws, error.processResult has the latest handle and collected output. Never repeat an uncertain start or write.`

func (r *CodeMode) hostTools() ([]protocol.CodeToolDefinition, error) {
	var definitions []protocol.CodeToolDefinition
	if r.invokeTool != nil {
		definitions = toolcontract.Definitions(r.budgets)
	}
	if r.actions != nil {
		definitions = append(definitions, protocol.CodeToolDefinition{
			Name: receiptTool, ToolName: protocol.ToolName{Name: receiptTool}, Kind: "function",
			Description: "Read your current Action receipt by request_id or the original idempotency_key. Supply exactly one. Returns immediately even if approval is pending. A missing receipt can race admission; do not resubmit.",
			InputSchema: &protocol.JSONSchema{Type: "object", Properties: map[string]protocol.JSONSchema{
				"request_id": {Type: "string"}, "idempotency_key": {Type: "string"},
			}},
		})
	}
	definitions, err := toolcontract.HostToolDefinitions(definitions)
	if err != nil {
		return nil, err
	}
	if r.actions != nil {
		snapshot := r.actions.Catalog()
		directProcesses := make(map[string]int)
		for _, group := range snapshot.Groups {
			for _, action := range group.GetActions() {
				if !snapshot.Ready(action) {
					continue
				}
				direct := snapshot.DirectTool(group.GetKey(), action.GetName()) != nil
				definition, err := toolDefinition(group.GetKey(), action, snapshot.Profiles, direct)
				if err != nil {
					return nil, err
				}
				if direct && group.GetKey() == "processes" {
					directProcesses[action.GetName()] = len(definitions)
				}
				definitions = append(definitions, definition)
			}
		}
		describeProcessHelper(definitions, directProcesses)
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

// Provider tool descriptions are frozen; advertise the helper in the cell's live ALL_TOOLS catalog.
func describeProcessHelper(definitions []protocol.CodeToolDefinition, directProcesses map[string]int) {
	for _, dependency := range [...]string{"GetExecutor", "StartProcess", "ReadProcess", "ReleaseProcess", "WriteProcess"} {
		if _, ok := directProcesses[dependency]; !ok {
			return
		}
	}
	definitions[directProcesses["GetExecutor"]].Description += "\n\n" + processHelperDescription
}

// hostActionDefinition makes the absence of Agentplane's tool-schema validation visible in ALL_TOOLS.
func hostActionDefinition(namespace string, action *pb.Action, profiles map[string]*pb.ExecutionProfile) (protocol.CodeToolDefinition, error) {
	return toolDefinition(namespace, action, profiles, false)
}

func toolDefinition(namespace string, action *pb.Action, profiles map[string]*pb.ExecutionProfile, direct bool) (protocol.CodeToolDefinition, error) {
	schema := action.GetInputSchema().AsMap()
	description := action.GetDescription()
	if direct || len(action.GetAllowedProfileIds()) != 0 {
		schema = profiledActionSchema(schema, action.GetAllowedProfileIds())
		if direct {
			schema["required"] = []string{"arguments"}
			description += "\nOmit execution_profile_id to call directly as your Session Identity. To request another profile via Actions, specify its ID."
		} else if action.GetRpcMethod() != "" {
			schema["required"] = []string{"arguments", "execution_profile_id"}
			description += "\nDirect RPC unavailable. Submitting this Action requires an explicit execution_profile_id."
		} else {
			description += profileDescription(action.GetAllowedProfileIds(), profiles)
		}
	}
	if slices.ContainsFunc(action.GetAllowedProfileIds(), func(id string) bool { return allowsNamedIdentity(profiles[id]) }) {
		schema["properties"].(map[string]any)["run_as_identity_uid"] = map[string]any{
			"type": "string", "pattern": "^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$",
			"description": "UID of the Identity to run as. A person signed in with that Identity's login must approve. Set outside arguments with a caller profile that permits named approval.",
		}
		description += "\nTo ask an operator to approve and run this Action, select a caller profile that permits named approval and supply run_as_identity_uid."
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

func profiledActionSchema(actionSchema map[string]any, allowedProfileIDs []string) map[string]any {
	properties := map[string]any{"arguments": actionSchema}
	if len(allowedProfileIDs) != 0 {
		properties["execution_profile_id"] = map[string]any{
			"type": "string", "enum": allowedProfileIDs,
			"description": "Action Service execution profile ID. This is submission metadata, not an Action argument.",
		}
	}
	wrapped := map[string]any{
		"type":                 "object",
		"properties":           properties,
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
	description.WriteString("\n\nThis profiled Action takes {arguments, execution_profile_id}. Put the normal Action input inside arguments; choose an allowed profile ID for execution_profile_id. The profile ID is not passed as an Action argument. The Action Service resolves a missing ID when only one profile is allowed and rejects a missing or disallowed choice otherwise. A policy with an execution_profile_id selector matches only that exact ID; a policy without a selector matches only unprofiled submissions.\n\nAllowed execution profiles:")
	for _, id := range allowedProfileIDs {
		profile := profiles[id]
		if profile == nil {
			fmt.Fprintf(&description, "\n- %s: profile details are unavailable from the current catalog.", id)
			continue
		}
		mode := strings.ToLower(strings.TrimPrefix(profile.GetMode().String(), "EXECUTION_PROFILE_MODE_"))
		fmt.Fprintf(&description, "\n- %s (%s): %s", profile.GetId(), mode, profile.GetDescription())
	}
	return description.String()
}

func allowsNamedIdentity(profile *pb.ExecutionProfile) bool {
	return profile.GetMode() == pb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY && profile.GetAllowNamedIdentity()
}

type profiledActionInput struct {
	Arguments          json.RawMessage `json:"arguments"`
	ExecutionProfileID json.RawMessage `json:"execution_profile_id"`
	RunAsIdentityUID   json.RawMessage `json:"run_as_identity_uid"`
}

func actionSubmission(action *pb.Action, input json.RawMessage) (*structpb.Struct, *string, *string, error) {
	if len(action.GetAllowedProfileIds()) == 0 && action.GetRpcMethod() == "" {
		arguments := new(structpb.Struct)
		if err := protojson.Unmarshal(input, arguments); err != nil {
			return nil, nil, nil, fmt.Errorf("Action arguments must be a JSON object: %w", err)
		}
		return arguments, nil, nil, nil
	}
	trimmedInput := bytes.TrimSpace(input)
	if len(trimmedInput) == 0 || trimmedInput[0] != '{' {
		return nil, nil, nil, fmt.Errorf("profiled Action input must be an object containing arguments and execution_profile_id")
	}
	var parsed profiledActionInput
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&parsed); err != nil {
		return nil, nil, nil, fmt.Errorf("profiled Action input is invalid: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, nil, nil, fmt.Errorf("profiled Action input has trailing JSON")
		}
		return nil, nil, nil, fmt.Errorf("profiled Action input is invalid: %w", err)
	}
	if len(parsed.Arguments) == 0 || string(parsed.Arguments) == "null" {
		return nil, nil, nil, fmt.Errorf("profiled Action input requires an arguments object")
	}
	var profileID *string
	if len(parsed.ExecutionProfileID) != 0 {
		if string(parsed.ExecutionProfileID) == "null" {
			return nil, nil, nil, fmt.Errorf("execution_profile_id must be a string when supplied")
		}
		var value string
		if err := json.Unmarshal(parsed.ExecutionProfileID, &value); err != nil {
			return nil, nil, nil, fmt.Errorf("execution_profile_id must be a string when supplied: %w", err)
		}
		profileID = &value
	}
	arguments := new(structpb.Struct)
	if err := protojson.Unmarshal(parsed.Arguments, arguments); err != nil {
		return nil, nil, nil, fmt.Errorf("Action arguments must be a JSON object: %w", err)
	}
	var runAs *string
	if len(parsed.RunAsIdentityUID) != 0 {
		var uid string
		if err := json.Unmarshal(parsed.RunAsIdentityUID, &uid); err != nil || uid == "" {
			return nil, nil, nil, fmt.Errorf("run_as_identity_uid must be a nonempty string when supplied")
		}
		runAs = &uid
	}
	return arguments, profileID, runAs, nil
}

func (r *CodeMode) invokeAction(ctx context.Context, intent string, invocation codemode.ToolInvocation) (codemode.DelegateResult, codemode.DelegateResult, error) {
	var empty codemode.DelegateResult
	reject := func(message string) (codemode.DelegateResult, codemode.DelegateResult, error) {
		if err := r.finishToolIntent(ctx, intent, toolError(message), nil); err != nil {
			return empty, empty, err
		}
		reply := codemode.DelegateResult{Status: "error", Message: message}
		return reply, reply, nil
	}
	if r.actions == nil {
		return reject("Actions are not configured")
	}
	if invocation.ToolName.Namespace == nil {
		// Read directly under the Session's delegation. Submitting a lookup as
		// another Action could itself require approval or lose its receipt.
		var fields map[string]string
		if err := json.Unmarshal(invocation.Input, &fields); err != nil || len(fields) != 1 ||
			(fields["request_id"] == "" && fields["idempotency_key"] == "") {
			return reject("Supply exactly one of request_id or idempotency_key")
		}
		var receipt *pb.ActionRequest
		var err error
		if id := fields["request_id"]; id != "" {
			receipt, err = r.actions.Get(ctx, id)
		} else {
			receipt, err = r.actions.Recover(ctx, fields["idempotency_key"])
		}
		if err != nil {
			return reject("Action receipt lookup failed: " + err.Error())
		}
		encoded, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(receipt)
		if err != nil {
			return empty, empty, err
		}
		return r.finishActionTool(ctx, intent, encoded)
	}
	snapshot := r.actions.Catalog()
	if snapshot.Groups == nil {
		return reject("Action catalog is not yet available")
	}
	group := snapshot.Groups[*invocation.ToolName.Namespace]
	kind := group.GetExecutorKind()
	var action *pb.Action
	for _, candidate := range group.GetActions() {
		if candidate.GetName() == invocation.ToolName.Name && snapshot.Ready(candidate) {
			action = candidate
			break
		}
	}
	if action == nil || kind == pb.ExecutorKind_EXECUTOR_KIND_UNSPECIFIED {
		return reject("Action is not in the current catalog")
	}
	arguments, profileID, runAs, err := actionSubmission(action, invocation.Input)
	if err != nil {
		return reject("Invalid Action input: " + err.Error())
	}
	// Without a profile, a direct tool calls the service as the Session Identity.
	if binding := snapshot.DirectTool(action.GetGroup(), action.GetName()); binding != nil && profileID == nil && runAs == nil {
		raw, err := protojson.Marshal(arguments)
		if err != nil {
			return reject("Invalid RPC arguments")
		}
		reply, err := r.actions.DirectTool(ctx, binding, raw)
		if err != nil {
			return reject(binding.DescribeFailure(err))
		}
		result, err := actionresult.StructuredResult(reply)
		if err != nil {
			return empty, empty, err
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			return empty, empty, err
		}
		return r.finishActionTool(ctx, intent, encoded)
	}
	// A stale tool or a failed reflection refresh must never turn a
	// caller RPC into a submission under the sole remaining profile.
	if runAs != nil {
		if profileID == nil || !slices.Contains(action.GetAllowedProfileIds(), *profileID) || !allowsNamedIdentity(snapshot.Profiles[*profileID]) {
			return reject("run_as_identity_uid requires an explicit caller profile that permits named approval.")
		}
	} else if kind == pb.ExecutorKind_EXECUTOR_KIND_GRPC && (profileID == nil ||
		snapshot.Profiles[*profileID].GetMode() != pb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE ||
		!slices.Contains(action.GetAllowedProfileIds(), *profileID)) {
		return reject("Direct RPC is unavailable. Refresh the tool list.")
	}
	// RecordToolIntent committed this key before any submission. A lost response is recovered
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
		RunAsIdentityUid:   runAs,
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
			// Finish the tool call with an error, leaving the Action outcome
			// explicitly unknown. A missing receipt can race admission.
			return reject(fmt.Sprintf("Action submission outcome unknown. Use get_action_request with idempotency_key %s before taking further action; do not resubmit. Submit: %v; receipt lookup: %v", intent, submitErr, err))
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
	return r.finishActionTool(ctx, intent, encoded)
}

func (r *CodeMode) finishActionTool(ctx context.Context, intent string, encoded json.RawMessage) (codemode.DelegateResult, codemode.DelegateResult, error) {
	var empty codemode.DelegateResult
	if err := r.finishToolIntent(ctx, intent, &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Output{Output: encoded}}, encoded); err != nil {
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
