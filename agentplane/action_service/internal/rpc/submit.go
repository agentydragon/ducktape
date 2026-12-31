package rpc

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/grpcgate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policies"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/argumentschema"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

// providerTimeout bounds the decision provider at admission: a GitHub lookup that has not answered
// by then confirms nothing, so the request waits for an operator.
const providerTimeout = 5 * time.Second

// Submissions is what SubmitActionRequest admits a request against, beside the catalog, which holds the Actions a
// request may name with their input schemas, and the policy index.
type Submissions struct {
	// Executors says which of the catalog's Actions this service runs: an Action no Executor runs is refused.
	Executors worker.Executors
	// Provider decides from the caller's PolicyBindings as the policy index resolves them at admission.
	Provider *policies.Provider
}

func (s *Service) SubmitActionRequest(ctx context.Context, request *action_servicepb.SubmitActionRequestRequest) (*action_servicepb.SubmitActionRequestResponse, error) {
	var caller store.Owner
	var fromOperator bool
	switch principal := grpcgate.Admitted(ctx).Principal.(type) {
	case store.Owner:
		caller = principal
	case store.OperatorPrincipal:
		id, found, err := s.gate.IdentityForOperator(principal)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "the operator Identity cannot be verified")
		}
		if !found {
			return nil, status.Error(codes.PermissionDenied, "operator login has no Identity")
		}
		caller = store.IdentityPrincipal{Identity: store.Identity{Name: id.Name, UID: id.UID}}
		fromOperator = true
	default:
		// A service reader acts as no caller.
		return nil, grpcgate.ErrUnauthenticated
	}
	input, arguments, err := submission(request)
	if err != nil {
		return nil, err
	}
	group, definition, err := s.runnable(ctx, input.Action)
	if err != nil {
		return nil, err
	}
	// Never infer elevated authority from a singleton offer. This also
	// refuses old direct-tool submissions during a rolling upgrade.
	if group.Reflected() && (request.ExecutionProfileId == nil ||
		(request.GetExecutionProfileId() != group.ServiceProfileID &&
			((request.ActingIdentityUid == nil && !fromOperator) || request.GetExecutionProfileId() != group.CallerProfileID))) {
		return nil, invalidRequest("call the RPC directly as yourself or explicitly select the Action Service profile")
	}
	if request.GetRequireUnprofiled() && (request.ExecutionProfileId != nil || len(definition.AllowedProfiles) != 0) {
		return nil, invalidRequest("require_unprofiled requires an unprofiled Action and no execution_profile_id")
	}
	input.ExecutionProfile, err = s.executionProfile(definition, request.ExecutionProfileId)
	if err != nil {
		return nil, err
	}
	if fromOperator || request.ActingIdentityUid != nil {
		if input.ExecutionProfile.GetMode() != action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY ||
			!input.ExecutionProfile.GetAllowNamedIdentity() {
			return nil, invalidRequest("named Identities require an enabled caller Identity profile")
		}
	}
	if requested := request.ActingIdentityUid; requested != nil {
		uid, err := canonicaluuid.ParseCanonical(*requested)
		if err != nil {
			return nil, invalidRequest("acting_identity_uid must be a canonical nonzero UUID")
		}
		self, isIdentity := caller.(store.IdentityPrincipal)
		if isIdentity && self.Identity.UID == uid.String() {
			if group.Reflected() && !fromOperator {
				return nil, invalidRequest("call the RPC directly as yourself; a named acting Identity must differ from the caller")
			}
		} else {
			if request.GetDecidedOnly() {
				return nil, status.Error(codes.PermissionDenied, "a different acting Identity requires an operator decision")
			}
			_, found, err := s.gate.OperatorForIdentity(uid.String())
			if err != nil {
				return nil, status.Error(codes.Unavailable, "the acting Identity cannot be verified")
			}
			if !found {
				return nil, status.Error(codes.FailedPrecondition, "acting Identity must be live and have an operator login")
			}
			input.ActingIdentityUID = requested
		}
	}
	if binding := request.GetDirectTool(); binding != nil {
		profile, offered := group.DirectTools[input.Action.Name]
		selected, selectErr := executionprofile.SelectID(definition.AllowedProfiles, profile)
		kind, _ := executorView(group)
		if !request.GetDecidedOnly() || !offered || selectErr != nil ||
			kind != binding.GetExecutorKind() || definition.RPCMethod != binding.GetRpcMethod() ||
			(selected == nil && !request.GetRequireUnprofiled()) ||
			(selected != nil && request.GetExecutionProfileId() != *selected) {
			return nil, invalidRequest("direct tool binding changed; refresh the tool list")
		}
	}
	switch err := definition.CheckArguments(ctx, arguments); {
	case err != nil && ctx.Err() != nil:
		return nil, status.FromContextError(ctx.Err()).Err()
	case errors.Is(err, argumentschema.ErrPatternEvaluation):
		return nil, status.Error(codes.Unavailable, "the Action input schema could not be evaluated")
	case errors.Is(err, catalog.ErrInvalidArguments):
		return nil, status.Error(codes.InvalidArgument, err.Error())
	case err != nil:
		slog.ErrorContext(ctx, "an Action's input schema cannot be used",
			"group", input.Action.Group, "action", input.Action.Name, "error", err)
		return nil, status.Error(codes.Internal, "the Action's input schema cannot be used")
	}
	admission := store.Admission{
		RPCMethod: definition.RPCMethod,
		RequestID: uuid.New(), Attribution: grpcgate.Admitted(ctx).Attribution,
		PresentationContract: definition.PresentationContract, PresentationBindingID: definition.PresentationBindingID,
	}
	if input.ActingIdentityUID == nil {
		switch decision := s.decide(ctx, caller, group, input.Action, input.ExecutionProfile, arguments).(type) {
		case policies.Allow:
			admission.Vote = &decision.Vote
		case policies.NoOpinion:
			if request.GetDecidedOnly() {
				// Nothing is stored, so no operator is asked and the key stays unused.
				return nil, status.Error(codes.PermissionDenied, decision.ReasonDescription)
			}
		}
	}
	submitted, err := s.store.Submit(ctx, caller, input, admission)
	if err != nil {
		return nil, err
	}
	view, err := requestView(submitted)
	if err != nil {
		return nil, err
	}
	return &action_servicepb.SubmitActionRequestResponse{ActionRequest: view}, nil
}

// submission reads a submission's envelope, and its arguments as jsonschema.UnmarshalJSON decodes them, which is how
// the input schema and the policies read them.
func submission(request *action_servicepb.SubmitActionRequestRequest) (store.ActionRequestInput, map[string]any, error) {
	if request.GetArguments() == nil {
		return store.ActionRequestInput{}, nil, invalidRequest("arguments are required: {} for an Action without arguments")
	}
	document, err := protojson.Marshal(request.GetArguments())
	if err != nil {
		return store.ActionRequestInput{}, nil, invalidRequest("arguments are not JSON: %v", err)
	}
	input := store.ActionRequestInput{
		IdempotencyKey: request.GetIdempotencyKey(),
		Action:         store.ActionIdentity{Group: request.GetAction().GetGroup(), Name: request.GetAction().GetName()},
		Arguments:      document, Title: request.GetTitle(), Description: request.Description,
	}
	if err := input.Validate(); err != nil {
		return store.ActionRequestInput{}, nil, err
	}
	arguments, err := jsonschema.UnmarshalJSON(bytes.NewReader(document))
	if err != nil {
		return store.ActionRequestInput{}, nil, invalidRequest("arguments are not JSON: %v", err)
	}
	// Validate held them to a JSON object.
	return input, arguments.(map[string]any), nil
}

func (s *Service) executionProfile(definition catalog.ActionDefinition, requestedID *string) (*action_servicepb.ExecutionProfile, error) {
	id, err := executionprofile.SelectID(definition.AllowedProfiles, requestedID)
	if err != nil {
		return nil, invalidRequest("%s", err)
	}
	if id == nil {
		return nil, nil
	}
	profile, found := s.catalog.Profile(*id)
	if !found {
		return nil, status.Error(codes.Unavailable, "the selected execution profile is no longer configured")
	}
	return profile, nil
}

// runnable is the group and definition of an Action this service runs. One the catalog does not offer, or of a group
// no Executor runs, it cannot run; one of a group that is unavailable it may run once the group is back.
func (s *Service) runnable(ctx context.Context, action store.ActionIdentity) (*catalog.Group, catalog.ActionDefinition, error) {
	group, definition, err := s.catalog.Resolve(ctx, action.Group, action.Name)
	switch {
	case errors.Is(err, catalog.ErrUnavailable):
		return nil, definition, status.Error(codes.Unavailable, catalog.ErrUnavailable.Error())
	case err != nil:
		return nil, definition, status.Errorf(codes.InvalidArgument, "unsupported group/action %s/%s", action.Group, action.Name)
	}
	if executor, _ := s.submissions.Executors.Route(action); executor == nil {
		return nil, definition, status.Errorf(codes.InvalidArgument, "unsupported group/action %s/%s", action.Group, action.Name)
	}
	return group, definition, nil
}

// decide approves a history wait as the caller, and asks the decision provider about any other
// request, against the caller's bindings as the policy index holds them now. Nothing else is decided while the index is
// unavailable. Bindings name only Identities, so a ServiceAccount caller has none.
func (s *Service) decide(ctx context.Context, caller store.Owner, group *catalog.Group, action store.ActionIdentity, profile *action_servicepb.ExecutionProfile, arguments map[string]any) policies.Decision {
	var bindings []policies.Binding
	if identity, ok := caller.(store.IdentityPrincipal); ok {
		// The hand-written history wait still runs as the caller.
		if !group.Reflected() && group.CallerProfileID != "" && profile.GetId() == group.CallerProfileID {
			description := ownAuthority
			return policies.Allow{Vote: store.ProviderVote{
				Verdict: store.VerdictAllow,
				Policy: store.PolicyDecision{
					ReasonCode:        action_servicepb.PolicyDecision_REASON_CODE_OWN_IDENTITY,
					ReasonDescription: &description,
				},
			}}
		}
		bindings = s.policy.ResolveBindings(reader.Identity{UID: identity.Identity.UID})
	}
	ctx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	return s.submissions.Provider.Decide(ctx, bindings, action, profile, arguments)
}

// ownAuthority explains a Decision that approves an Agentplane RPC the caller makes as itself.
const ownAuthority = "runs under the caller's own authority"
