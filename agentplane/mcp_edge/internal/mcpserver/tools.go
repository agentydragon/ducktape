package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionresult"
)

// tools serve Action calls and static guide reads. Action calls reach core with the verified caller's context;
// guide reads use the documentation service and create no Action.
type tools struct {
	core              pb.ActionServiceClient
	docsURL           string
	docsTimeout       time.Duration
	maxWaitSeconds    float64
	directWaitSeconds float64
}

type actionIdentity struct {
	Group string `json:"group"`
	Name  string `json:"name"`
}

// waitOptions is a call's wait object; the input schema supplies its defaults and bounds its values.
type waitOptions struct {
	WaitSeconds float64 `json:"wait_seconds"`
	WaitUntil   string  `json:"wait_until"`
}

type listActionsInput struct {
	Group         *string         `json:"group"`
	After         *actionIdentity `json:"after"`
	Limit         int             `json:"limit"`
	IncludeFields []string        `json:"include_fields"`
}

type getActionInput struct {
	Group         string   `json:"group"`
	Name          string   `json:"name"`
	IncludeFields []string `json:"include_fields"`
}

type getActionGroupInput struct {
	Group string `json:"group"`
}

type groupWarning struct {
	Action string `json:"action"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

type schemaValidationView struct {
	Status string  `json:"status"`
	Reason *string `json:"reason,omitempty"`
	Detail *string `json:"detail,omitempty"`
}

type executionProfileView struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Mode        string `json:"mode"`
}

func profileView(profile *pb.ExecutionProfile) executionProfileView {
	return executionProfileView{
		ID:          profile.GetId(),
		Description: profile.GetDescription(),
		Mode:        strings.ToLower(strings.TrimPrefix(profile.GetMode().String(), "EXECUTION_PROFILE_MODE_")),
	}
}

func (t *tools) listExecutionProfiles(ctx context.Context, _ struct{}) (*mcp.CallToolResult, error) {
	response, err := t.core.ListExecutionProfiles(ctx, &pb.ListExecutionProfilesRequest{})
	if err != nil {
		return nil, err
	}
	profiles := make([]executionProfileView, 0, len(response.GetExecutionProfiles()))
	for _, profile := range response.GetExecutionProfiles() {
		profiles = append(profiles, profileView(profile))
	}
	return actionresult.StructuredResult(struct {
		ExecutionProfiles []executionProfileView `json:"execution_profiles"`
	}{ExecutionProfiles: profiles})
}

type getExecutionProfileInput struct {
	ProfileID string `json:"profile_id"`
}

func (t *tools) getExecutionProfile(ctx context.Context, input getExecutionProfileInput) (*mcp.CallToolResult, error) {
	response, err := t.core.GetExecutionProfile(ctx, &pb.GetExecutionProfileRequest{ProfileId: input.ProfileID})
	if err != nil {
		return nil, err
	}
	return actionresult.StructuredResult(profileView(response.GetExecutionProfile()))
}

// schemaValidation translates a missing or unrecognized status to unknown, never to enforced.
func schemaValidation(validation *pb.InputSchemaValidation) schemaValidationView {
	view := schemaValidationView{Status: "unknown"}
	switch validation.GetStatus() {
	case pb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_ENFORCED:
		view.Status = "enforced"
	case pb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED:
		view.Status = "not_enforced"
		switch validation.GetReason() {
		case pb.InputSchemaValidationReason_INPUT_SCHEMA_VALIDATION_REASON_SCHEMA_COMPILE_FAILED:
			reason := "schema_compile_failed"
			view.Reason = &reason
		}
		view.Detail = validation.Detail
	}
	return view
}

type groupHealth struct {
	State           string     `json:"state"`
	Reason          *string    `json:"reason,omitempty"`
	LastDiscoveryAt *time.Time `json:"last_discovery_at,omitempty"`
	RetryAt         *time.Time `json:"retry_at,omitempty"`
	Failures        int32      `json:"failures"`
}

// lookupGroup reads the caller's current catalog. A missing group is distinct
// from an unavailable one, whose health and executor are still visible.
func (t *tools) lookupGroup(ctx context.Context, key string) (*pb.ActionGroup, error) {
	response, err := t.core.ListActionGroups(ctx, &pb.ListActionGroupsRequest{})
	if err != nil {
		return nil, err
	}
	return findGroup(response, key), nil
}

func findGroup(response *pb.ListActionGroupsResponse, key string) *pb.ActionGroup {
	for _, group := range response.GetActionGroups() {
		if group.GetKey() == key {
			return group
		}
	}
	return nil
}

func sortedGroups(catalog *pb.ListActionGroupsResponse) []*pb.ActionGroup {
	return slices.SortedFunc(slices.Values(catalog.GetActionGroups()), func(a, b *pb.ActionGroup) int {
		return strings.Compare(a.GetKey(), b.GetKey())
	})
}

// getActionGroup shows the connection state even when it is unavailable and offers no Actions.
func (t *tools) getActionGroup(ctx context.Context, input getActionGroupInput) (*mcp.CallToolResult, error) {
	group, err := t.lookupGroup(ctx, input.Group)
	if err != nil {
		return nil, err
	}
	if group == nil {
		return nil, unknownGroup
	}
	warnings := []groupWarning{}
	for _, action := range group.GetActions() {
		if action.GetInputSchemaValidation().GetStatus() == pb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED {
			warnings = append(warnings, groupWarning{Action: action.GetName(), Code: "input_schema_not_enforced", Detail: action.GetInputSchemaValidation().GetDetail()})
		}
	}
	slices.SortFunc(warnings, func(a, b groupWarning) int { return strings.Compare(a.Action, b.Action) })
	view := struct {
		Group     string         `json:"group"`
		Title     string         `json:"title"`
		Available bool           `json:"available"`
		Health    *groupHealth   `json:"health"`
		Warnings  []groupWarning `json:"warnings"`
	}{Group: group.GetKey(), Title: group.GetTitle(), Available: group.GetAvailable(), Warnings: warnings}
	if health := group.GetHealth(); health != nil {
		view.Health = &groupHealth{State: strings.ToLower(strings.TrimPrefix(health.GetState().String(), "MCP_LIFECYCLE_")), Failures: health.GetFailures()}
		if health.Reason != nil {
			reason := strings.ToLower(strings.TrimPrefix(health.GetReason().String(), "MCP_UNAVAILABLE_REASON_"))
			view.Health.Reason = &reason
		}
		if stamp := health.GetLastDiscoveryAt(); stamp != nil {
			at := stamp.AsTime()
			view.Health.LastDiscoveryAt = &at
		}
		if stamp := health.GetRetryAt(); stamp != nil {
			at := stamp.AsTime()
			view.Health.RetryAt = &at
		}
	}
	return actionresult.StructuredResult(view)
}

type getActionPolicyInput struct {
	Target        string   `json:"target"`
	IncludeFields []string `json:"include_fields"`
}

type requestActionInput struct {
	Request struct {
		IdempotencyKey     string         `json:"idempotency_key"`
		Action             actionIdentity `json:"action"`
		Arguments          map[string]any `json:"arguments"`
		Title              string         `json:"title"`
		Description        *string        `json:"description"`
		ExecutionProfileID *string        `json:"execution_profile_id"`
	} `json:"request"`
	Wait          waitOptions `json:"wait"`
	IncludeFields []string    `json:"include_fields"`
	RespondWith   string      `json:"respond_with"`
}

// namedRequest names one of the caller's requests by exactly one of its id and its idempotency key.
type namedRequest struct {
	RequestID      *string     `json:"request_id"`
	IdempotencyKey *string     `json:"idempotency_key"`
	Wait           waitOptions `json:"wait"`
}

type getActionRequestInput struct {
	namedRequest
	IncludeFields []string `json:"include_fields"`
}

type cancelActionRequestInput struct {
	RequestID     string   `json:"request_id"`
	IncludeFields []string `json:"include_fields"`
}

type listActionRequestEventsInput struct {
	RequestID     string `json:"request_id"`
	AfterSequence int64  `json:"after_sequence"`
	Limit         int    `json:"limit"`
}

func listActions(catalog *pb.ListActionGroupsResponse, input listActionsInput) (*mcp.CallToolResult, error) {
	var groups []*pb.ActionGroup
	if input.Group != nil {
		group := findGroup(catalog, *input.Group)
		if group == nil {
			return nil, unknownGroup
		}
		if input.After != nil && input.After.Group != *input.Group {
			return nil, afterElsewhere
		}
		groups = []*pb.ActionGroup{group}
	} else {
		groups = sortedGroups(catalog)
	}
	view := actionPage{Actions: []actionSummary{}}
scan:
	for _, group := range groups {
		actions := slices.SortedFunc(slices.Values(group.GetActions()), func(a, b *pb.Action) int {
			return strings.Compare(a.GetName(), b.GetName())
		})
		for _, action := range actions {
			if input.After != nil && !after(group.GetKey(), action.GetName(), *input.After) {
				continue
			}
			if len(view.Actions) == input.Limit {
				last := view.Actions[len(view.Actions)-1]
				view.NextAfter = &actionIdentity{Group: last.Group, Name: last.Name}
				break scan
			}
			view.Actions = append(view.Actions, summarize(group.GetKey(), group.GetAvailable(), action, input.IncludeFields))
		}
	}
	return actionresult.StructuredResult(view)
}

type actionPage struct {
	Actions   []actionSummary `json:"actions"`
	NextAfter *actionIdentity `json:"next_after,omitempty"`
}

// after reports whether group/name comes after the cursor in (group, name) order.
func after(group, name string, cursor actionIdentity) bool {
	if order := strings.Compare(group, cursor.Group); order != 0 {
		return order > 0
	}
	return name > cursor.Name
}

type actionSummary struct {
	DirectToolProfileID   *string                 `json:"direct_tool_profile_id,omitempty"`
	Group                 string                  `json:"group"`
	Name                  string                  `json:"name"`
	Available             bool                    `json:"available"`
	AllowedProfiles       []string                `json:"allowed_profiles"`
	InputSchema           shown[*structpb.Struct] `json:"input_schema,omitzero"`
	Description           shown[string]           `json:"description,omitzero"`
	InputSchemaValidation schemaValidationView    `json:"input_schema_validation"`
}

// Advertise the UID-only form for every mount of CreateSession.
func toolInputSchema(action *pb.Action) *structpb.Struct {
	schema := action.GetInputSchema()
	if action.GetRpcMethod() != dispatcherpb.SessionDispatcherService_CreateSession_FullMethodName {
		return schema
	}
	schema = proto.CloneOf(schema)
	for _, path := range [][]string{
		{"identity"},
		{"spec", "placement", "environment_hosted", "environment"},
		{"spec", "placement", "central_sampler_v1", "executor_environment"},
	} {
		ref := schema
		for _, field := range path {
			ref = ref.GetFields()["properties"].GetStructValue().GetFields()[field].GetStructValue()
		}
		props := ref.GetFields()["properties"].GetStructValue().GetFields()
		if props["uid"] == nil || props["name"] == nil {
			continue
		}
		// Never hide a required field in an older catalog.
		required := ref.GetFields()["required"].GetListValue().GetValues()
		if slices.ContainsFunc(required, func(v *structpb.Value) bool { return v.GetStringValue() == "name" }) {
			continue
		}
		delete(props, "name")
		if len(required) == 0 {
			ref.Fields["required"] = structpb.NewListValue(&structpb.ListValue{Values: []*structpb.Value{structpb.NewStringValue("uid")}})
		}
		if path[0] == "identity" {
			ref.Fields["description"] = structpb.NewStringValue("Required acting Identity UID, including when creating a Session for yourself.")
		}
	}
	return schema
}

func summarize(group string, available bool, action *pb.Action, fields []string) actionSummary {
	allowedProfiles := slices.Clone(action.GetAllowedProfileIds())
	if allowedProfiles == nil {
		allowedProfiles = []string{}
	}
	view := actionSummary{
		Group: group, Name: action.GetName(), Available: available,
		AllowedProfiles: allowedProfiles, DirectToolProfileID: action.DirectToolProfileId,
		InputSchemaValidation: schemaValidation(action.GetInputSchemaValidation()),
	}
	if slices.Contains(fields, "input_schema") {
		view.InputSchema = show(object(toolInputSchema(action)))
	}
	if slices.Contains(fields, "description") {
		view.Description = show(action.GetDescription())
	}
	return view
}

func (t *tools) getAction(ctx context.Context, input getActionInput) (*mcp.CallToolResult, error) {
	response, err := t.core.GetAction(ctx, &pb.GetActionRequest{GroupKey: input.Group, ActionKey: input.Name})
	if err != nil {
		return nil, actionError(err, input.Group, input.Name)
	}
	// The core answers UNAVAILABLE for a group that is not available.
	return actionresult.StructuredResult(summarize(input.Group, true, response.GetAction(), input.IncludeFields))
}

func (t *tools) getActionPolicy(ctx context.Context, input getActionPolicyInput) (*mcp.CallToolResult, error) {
	request := &pb.GetActionPolicyRequest{}
	if input.Target != "" && input.Target != "self" {
		if !canonicaluuid.Valid(input.Target) {
			return nil, toolError("target must be self or a canonical Identity UID")
		}
		request.IdentityUid = &input.Target
	}
	response, err := t.core.GetActionPolicy(ctx, request)
	if err != nil {
		return nil, err
	}
	// Older Action services ignore unknown selectors and default to self.
	if request.IdentityUid != nil && response.GetActionPolicy().GetIdentity().GetUid() != request.GetIdentityUid() {
		return nil, toolError("Action Service did not confirm the selected Identity")
	}
	d := &viewDecoder{}
	view := d.policyView(response.GetActionPolicy(), input.IncludeFields)
	return d.result(view)
}

func (t *tools) requestAction(ctx context.Context, input requestActionInput) (*mcp.CallToolResult, error) {
	if input.Wait.WaitSeconds > t.maxWaitSeconds {
		return nil, waitTooLong(t.maxWaitSeconds)
	}
	if input.RespondWith == "result" && !sameFields(input.IncludeFields, defaultReceiptFields) {
		return nil, fieldsNeedReceipt
	}
	arguments, err := structpb.NewStruct(input.Request.Arguments)
	if err != nil {
		return nil, fmt.Errorf("arguments: %w", err)
	}
	submitted, err := t.core.SubmitActionRequest(ctx, &pb.SubmitActionRequestRequest{
		IdempotencyKey:     input.Request.IdempotencyKey,
		Action:             &pb.ActionIdentity{Group: input.Request.Action.Group, Name: input.Request.Action.Name},
		Arguments:          arguments,
		Title:              input.Request.Title,
		Description:        input.Request.Description,
		ExecutionProfileId: input.Request.ExecutionProfileID,
	})
	if err != nil {
		return nil, submitError(err)
	}
	request := submitted.GetActionRequest()
	if input.Wait.WaitSeconds != 0 {
		if request, err = t.read(ctx, request.GetId(), input.Wait); err != nil {
			return nil, err
		}
	}
	switch input.RespondWith {
	case "result":
		group, err := t.lookupGroup(ctx, request.GetAction().GetGroup())
		if err != nil {
			return nil, err
		}
		if group == nil {
			return nil, fmt.Errorf("group %q of request %s is not configured", request.GetAction().GetGroup(), request.GetId())
		}
		return actionresult.Result(request, group.GetExecutorKind(), t.maxWaitSeconds)
	case "receipt":
		return receiptResult(request, input.IncludeFields)
	default:
		return nil, fmt.Errorf("respond_with %q", input.RespondWith)
	}
}

func sameFields(a, b []string) bool {
	for _, field := range a {
		if !slices.Contains(b, field) {
			return false
		}
	}
	for _, field := range b {
		if !slices.Contains(a, field) {
			return false
		}
	}
	return true
}

func receiptResult(request *pb.ActionRequest, fields []string) (*mcp.CallToolResult, error) {
	d := &viewDecoder{}
	view := d.receiptView(request, fields)
	return d.result(view)
}

func (t *tools) getActionRequest(ctx context.Context, input getActionRequestInput) (*mcp.CallToolResult, error) {
	request, err := t.namedReceipt(ctx, input.namedRequest)
	if err != nil {
		return nil, err
	}
	return receiptResult(request, input.IncludeFields)
}

// TODO: Reference a deduplicated result-format record from each stored result,
// so rendering historical results doesn't depend on the group still existing or
// having the same executor kind. Keep catalog lookup for legacy results.
func (t *tools) getActionResult(ctx context.Context, input namedRequest) (*mcp.CallToolResult, error) {
	request, err := t.namedReceipt(ctx, input)
	if err != nil {
		return nil, err
	}
	group, err := t.lookupGroup(ctx, request.GetAction().GetGroup())
	if err != nil {
		return nil, err
	}
	if group == nil {
		return nil, groupGone
	}
	return actionresult.Result(request, group.GetExecutorKind(), t.maxWaitSeconds)
}

// namedReceipt reads the request a caller names, waiting as it asks.
func (t *tools) namedReceipt(ctx context.Context, input namedRequest) (*pb.ActionRequest, error) {
	if input.Wait.WaitSeconds > t.maxWaitSeconds {
		return nil, waitTooLong(t.maxWaitSeconds)
	}
	if (input.RequestID == nil) == (input.IdempotencyKey == nil) {
		return nil, nameOneRequest
	}
	var requestID string
	if input.RequestID != nil {
		id, err := parseRequestID(*input.RequestID)
		if err != nil {
			return nil, err
		}
		requestID = id
	} else {
		listed, err := t.core.QueryActionRequests(ctx, &pb.QueryActionRequestsRequest{IdempotencyKey: input.IdempotencyKey, FieldMask: &fieldmaskpb.FieldMask{Paths: []string{"id"}}})
		if err != nil {
			return nil, requestError(err)
		}
		switch requests := listed.GetActionRequests(); len(requests) {
		case 0:
			return nil, requestNotFound
		case 1:
			requestID = requests[0].GetId()
		default:
			return nil, fmt.Errorf("core answered %d requests for one idempotency key", len(requests))
		}
	}
	return t.read(ctx, requestID, input.Wait)
}

func parseRequestID(text string) (string, error) {
	id, err := canonicaluuid.Parse(text)
	if err != nil {
		return "", toolError(fmt.Sprintf("request_id %q is not a UUID: %v", text, err))
	}
	return id.String(), nil
}

type cancellation struct {
	Outcome string  `json:"outcome"`
	Request receipt `json:"request"`
}

func (t *tools) cancelActionRequest(ctx context.Context, input cancelActionRequestInput) (*mcp.CallToolResult, error) {
	requestID, err := parseRequestID(input.RequestID)
	if err != nil {
		return nil, err
	}
	response, err := t.core.CancelActionRequest(ctx, &pb.CancelActionRequestRequest{RequestId: requestID})
	if err != nil {
		return nil, requestError(err)
	}
	d := &viewDecoder{}
	view := cancellation{
		Outcome: d.Enum(response.GetOutcome(), "CANCELLATION_OUTCOME_"),
		Request: d.receiptView(response.GetActionRequest(), input.IncludeFields),
	}
	return d.result(view)
}

type eventPage struct {
	Events            []event `json:"events"`
	NextAfterSequence *int64  `json:"next_after_sequence,omitempty"`
}

func (t *tools) listActionRequestEvents(ctx context.Context, input listActionRequestEventsInput) (*mcp.CallToolResult, error) {
	requestID, err := parseRequestID(input.RequestID)
	if err != nil {
		return nil, err
	}
	// One more than the page shows whether another follows.
	extra := int32(input.Limit + 1)
	response, err := t.core.ListActionRequestEvents(ctx, &pb.ListActionRequestEventsRequest{
		RequestId:     requestID,
		AfterSequence: input.AfterSequence,
		Limit:         &extra,
	})
	if err != nil {
		return nil, requestError(err)
	}
	events := response.GetEvents()
	d := &viewDecoder{}
	view := eventPage{Events: []event{}}
	for _, from := range events[:min(len(events), input.Limit)] {
		view.Events = append(view.Events, d.eventView(from))
	}
	if len(events) > input.Limit {
		next := events[input.Limit-1].GetSequence()
		view.NextAfterSequence = &next
	}
	return d.result(view)
}
