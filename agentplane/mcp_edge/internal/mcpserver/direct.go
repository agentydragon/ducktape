package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionresult"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/directtools"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
)

// directSeparator joins a direct tool's group and Action. A group that lists direct tools has none in its key, so a
// name splits at the first one.
const directSeparator = "__"

// directCallTitle is what an operator reading the history sees for a direct call, which no caller titled.
const directCallTitle = "Direct tool call"

var errSDKRejectedDirectToolMetadata = errors.New("SDK rejected direct tool metadata")

// policyActionIdentity distinguishes an unprofiled Action from a policy for one exact profile.
type policyActionIdentity struct {
	actionIdentity
	executionProfileID string
}

// directTools serves each group's reviewed direct tools as MCP tools of their own, named <group>__<action>.
// Each tool uses its registered profile selection. Tools are registered with the SDK so its normal
// dispatch and HTTP header validation apply. tools/list hides the ones no matching profile policy could auto-approve.
// The listing is presentation only: the core decides every call again, and a call no policy approves is refused
// before anything is stored.
func (t *tools) registerDirectTools(server *mcp.Server, catalog *pb.ListActionGroupsResponse,
	logger *slog.Logger, local map[string]bool,
) (map[string]policyActionIdentity, error) {
	direct := map[string]policyActionIdentity{}
	for _, group := range sortedGroups(catalog) {
		// Older Actions replicas still advertise caller-profile RPCs.
		// Only local reflection may register them, even while a peer is offline.
		if group.GetExecutorKind() == pb.ExecutorKind_EXECUTOR_KIND_GRPC {
			continue
		}
		for _, name := range slices.Sorted(slices.Values(group.GetDirectTools())) {
			action, selector := offered(group, name)
			if action == nil {
				continue
			}
			tool := t.directTool(group, action)
			if local[tool.Name] {
				continue
			}
			binding := &pb.DirectToolBinding{ExecutorKind: group.GetExecutorKind(), RpcMethod: action.GetRpcMethod()}
			if err := addDirectTool(server, tool, func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return t.handleDirectTool(ctx, logger, selector, binding, request)
			}); err != nil {
				return nil, fmt.Errorf("register direct tool %q: %w", tool.Name, err)
			}
			direct[tool.Name] = selector
		}
	}
	return direct, nil
}

// Stateless HTTP creates one server per request. Register the remote tools
// only for listing or a remote call: even a hung Actions peer must not block a local tool.
func (t *tools) registerReflected(server *mcp.Server, options Options) error {
	local := map[string]bool{}
	for _, b := range options.Reflected.Bindings() {
		tool := reflectedTool(b)
		local[tool.Name] = true
		err := addDirectTool(server, tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			delegated, err := options.ToolContext(ctx)
			if err != nil {
				return failedResult(ctx, options.Logger, tool.Name, toolError(err.Error())), nil
			}
			raw := req.Params.Arguments
			if len(raw) == 0 {
				raw = json.RawMessage("{}")
			}
			result, err := b.Call(delegated, raw)
			if err != nil {
				return failedResult(ctx, options.Logger, tool.Name, toolError(b.DescribeFailure(err))), nil
			}
			return actionresult.StructuredResult(result)
		})
		if err != nil {
			return err
		}
	}
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			switch v := req.(type) {
			case *mcp.CallToolRequest:
				if local[v.Params.Name] || !strings.Contains(v.Params.Name, directSeparator) {
					return next(ctx, method, req)
				}
			case *mcp.ListToolsRequest:
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
			default:
				return next(ctx, method, req)
			}
			catalog, err := t.core.ListActionGroups(ctx, &pb.ListActionGroupsRequest{})
			if err != nil {
				options.Logger.WarnContext(ctx, "listing Action tools failed", "error", err)
				return next(ctx, method, req)
			}
			direct, err := t.registerDirectTools(server, catalog, options.Logger, local)
			if err != nil {
				return nil, err
			}
			return t.directTools(options.Logger, direct)(next)(ctx, method, req)
		}
	})
	return nil
}

// reflectedTool is a method the host calls as the agent: the service checks the agent's own access, and no Action
// or policy is involved.
func reflectedTool(b *directtools.Binding) *mcp.Tool {
	return &mcp.Tool{
		Name:        b.Group + directSeparator + b.Name,
		Title:       b.GroupTitle + ": " + b.Name,
		Description: b.Description,
		InputSchema: toolInputSchema(b.Action),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: b.Read},
	}
}

// addDirectTool converts the SDK's metadata validation panic into a registration error at the boundary where catalog
// metadata enters its registry. Keep the recover scoped to AddTool so unrelated panics still fail normally, and let the
// SDK remain the sole schema validator.
func addDirectTool(server *mcp.Server, tool *mcp.Tool, handler mcp.ToolHandler) (err error) {
	defer func() {
		if recover() != nil {
			err = errSDKRejectedDirectToolMetadata
		}
	}()
	server.AddTool(tool, handler)
	return nil
}

// directTools filters the SDK's paginated tool listing to the caller's policy. Every supported direct tool remains
// registered so a call the policy does not auto-approve still reaches the core's decided-only admission check.
func (t *tools) directTools(logger *slog.Logger, direct map[string]policyActionIdentity) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
			listRequest, ok := request.(*mcp.ListToolsRequest)
			if !ok || len(direct) == 0 {
				return next(ctx, method, request)
			}
			result, err := next(ctx, method, listRequest)
			if err != nil {
				return nil, err
			}
			listed, ok := result.(*mcp.ListToolsResult)
			if !ok || listed == nil {
				return nil, fmt.Errorf("SDK list-tools handler returned %T, want *mcp.ListToolsResult", result)
			}
			policy, err := t.core.GetActionPolicy(ctx, &pb.GetActionPolicyRequest{})
			if err != nil {
				logger.WarnContext(ctx, "listing auto-approved direct tools failed", "error", err)
				listed.Tools = filterDirectTools(listed.Tools, direct, nil)
				return listed, nil
			}
			candidates := map[policyActionIdentity]bool{}
			for _, identity := range policy.GetActionPolicy().GetAutoApprovalCandidates() {
				selector := policyActionIdentity{actionIdentity: actionIdentity{Group: identity.GetGroup(), Name: identity.GetName()}}
				selector.executionProfileID = identity.GetExecutionProfileId()
				candidates[selector] = true
			}
			listed.Tools = filterDirectTools(listed.Tools, direct, candidates)
			return listed, nil
		}
	}
}

func filterDirectTools(tools []*mcp.Tool, direct map[string]policyActionIdentity, candidates map[policyActionIdentity]bool) []*mcp.Tool {
	return slices.DeleteFunc(tools, func(tool *mcp.Tool) bool {
		selector, isDirect := direct[tool.Name]
		return isDirect && !candidates[selector]
	})
}

func (t *tools) handleDirectTool(ctx context.Context, logger *slog.Logger, selector policyActionIdentity, binding *pb.DirectToolBinding, request *mcp.CallToolRequest,
) (*mcp.CallToolResult, error) {
	// A submission finishes after its caller leaves; the wait still observes the transport context.
	ctx = context.WithoutCancel(ctx)
	name := request.Params.Name
	var arguments map[string]any
	if len(request.Params.Arguments) > 0 {
		if err := json.Unmarshal(request.Params.Arguments, &arguments); err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "arguments must be an object"}
		}
	}
	result, err := t.callDirect(ctx, binding, selector, arguments)
	if err != nil {
		return failedResult(ctx, logger, name, err), nil
	}
	return result, nil
}

// Registration and dispatch must agree on both the reviewed tool and its
// execution profile. An unavailable group offers no Actions.
func offered(group *pb.ActionGroup, name string) (*pb.Action, policyActionIdentity) {
	if !slices.Contains(group.GetDirectTools(), name) {
		return nil, policyActionIdentity{}
	}
	for _, action := range group.GetActions() {
		if action.GetName() != name {
			continue
		}
		id, err := executionprofile.SelectID(action.GetAllowedProfileIds(), action.DirectToolProfileId)
		if err != nil {
			return nil, policyActionIdentity{}
		}
		selector := policyActionIdentity{actionIdentity: actionIdentity{Group: group.GetKey(), Name: name}}
		if id != nil {
			selector.executionProfileID = *id
		}
		return action, selector
	}
	return nil, policyActionIdentity{}
}

func (t *tools) directTool(group *pb.ActionGroup, action *pb.Action) *mcp.Tool {
	// Some clients drop a tool without a title; an untitled Action takes its name.
	title := action.GetName()
	if action.Title != nil {
		title = action.GetTitle()
	}
	var schema any = map[string]any{"type": "object"}
	notEnforced := action.GetInputSchemaValidation().GetStatus() == pb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED
	if !notEnforced && len(action.GetInputSchema().GetFields()) > 0 {
		schema = toolInputSchema(action)
	}
	description := action.GetDescription()
	if profileID := action.GetDirectToolProfileId(); profileID != "" {
		description += "\nThis direct tool uses execution profile " + profileID + ". To request a different allowed profile, use request_action."
	}
	if notEnforced {
		description += "\n\nWarning: Agentplane does not validate arguments against this tool's input schema. " +
			action.GetInputSchemaValidation().GetDetail() + " Read the original schema with get_action."
	}
	var annotations *mcp.ToolAnnotations
	if hints := action.GetAnnotations(); hints != nil {
		annotations = &mcp.ToolAnnotations{
			ReadOnlyHint:    hints.GetReadOnlyHint(),
			DestructiveHint: hints.DestructiveHint,
			IdempotentHint:  hints.GetIdempotentHint(),
			OpenWorldHint:   hints.OpenWorldHint,
		}
	}
	return &mcp.Tool{
		Name:  group.GetKey() + directSeparator + action.GetName(),
		Title: group.GetTitle() + ": " + title,
		Description: description + "\n\nRuns as an Agentplane Action under your policy: a call it does not " +
			"approve automatically is refused without running, and one still running after " +
			fmt.Sprintf("%gs answers with a request id to wait on with get_action_result.", t.directWaitSeconds),
		InputSchema: schema,
		Annotations: annotations,
	}
}

// callDirect runs action as a request a policy decides at admission, and answers as its tool did once it finishes,
// or with the request to wait on once the direct wait passes.
func (t *tools) callDirect(ctx context.Context, binding *pb.DirectToolBinding, action policyActionIdentity, arguments map[string]any) (*mcp.CallToolResult, error) {
	fields, err := structpb.NewStruct(arguments)
	if err != nil {
		return nil, fmt.Errorf("arguments: %w", err)
	}
	submission := &pb.SubmitActionRequestRequest{
		IdempotencyKey:    "direct-" + uuid.NewString(),
		Action:            &pb.ActionIdentity{Group: action.Group, Name: action.Name},
		Arguments:         fields,
		Title:             directCallTitle,
		DecidedOnly:       true,
		DirectTool:        binding,
		RequireUnprofiled: action.executionProfileID == "",
	}
	if !submission.RequireUnprofiled {
		submission.ExecutionProfileId = &action.executionProfileID
	}
	submitted, err := t.core.SubmitActionRequest(ctx, submission)
	if err != nil {
		// The core reports this refusal before storage. Other UNAVAILABLE
		// replies can mean that only the response was lost.
		if status.Code(err) == codes.Unavailable && status.Convert(err).Message() == string(groupUnavailable) {
			return nil, groupUnavailable
		}
		switch status.Code(err) {
		case codes.PermissionDenied:
			return undecidedResult(action.actionIdentity, status.Convert(err).Message())
		case codes.InvalidArgument, codes.NotFound, codes.Unauthenticated:
			return nil, submitError(err)
		default:
			return nil, toolError(fmt.Sprintf("Submission outcome unknown. Check get_action_request(idempotency_key=%q) to reconcile. Do not repeat the direct call.", submission.IdempotencyKey))
		}
	}
	id := submitted.GetActionRequest().GetId()
	request, err := t.read(ctx, id, waitOptions{WaitSeconds: t.directWaitSeconds, WaitUntil: "terminal"})
	if err != nil {
		return nil, toolError(fmt.Sprintf("Action submitted but wait failed. Call get_action_result(request_id=%q) to recover. Do not repeat the direct call.", id))
	}
	return actionresult.Result(request, binding.GetExecutorKind(), t.maxWaitSeconds)
}

// undecidedResult refuses a call no policy decides, with the core's reasons and how to ask the operator instead.
func undecidedResult(action actionIdentity, reasons string) (*mcp.CallToolResult, error) {
	identity, err := json.Marshal(action)
	if err != nil {
		return nil, err
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{
			Text: "Not run, and nothing was submitted: no policy of yours approves this call automatically (" + reasons +
				"). To ask the operator instead, call request_action with action " + string(identity) +
				", these arguments, a title and a fresh idempotency_key.",
		}},
		IsError: true,
	}, nil
}

// failedResult answers a failed direct call as addTool answers a failed tool.
func failedResult(ctx context.Context, logger *slog.Logger, tool string, err error) *mcp.CallToolResult {
	result := &mcp.CallToolResult{}
	result.SetError(toolFailure(ctx, logger, tool, err))
	return result
}
