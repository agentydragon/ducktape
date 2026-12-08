package rpc

import (
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionstate"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// The views turn what the store reads into the messages the API answers with. A stored request no message can
// show fails with errStoredRequest.

var executionStates = map[store.ExecutionState]action_servicepb.ExecutionState{
	store.ExecutionPendingDispatch: action_servicepb.ExecutionState_EXECUTION_STATE_PENDING_DISPATCH,
	store.ExecutionDispatching:     action_servicepb.ExecutionState_EXECUTION_STATE_DISPATCHING,
	store.ExecutionRunning:         action_servicepb.ExecutionState_EXECUTION_STATE_RUNNING,
	store.ExecutionSucceeded:       action_servicepb.ExecutionState_EXECUTION_STATE_SUCCEEDED,
	store.ExecutionFailed:          action_servicepb.ExecutionState_EXECUTION_STATE_FAILED,
	store.ExecutionCancelled:       action_servicepb.ExecutionState_EXECUTION_STATE_CANCELLED,
	store.ExecutionUnknown:         action_servicepb.ExecutionState_EXECUTION_STATE_EXECUTION_UNKNOWN,
}

var verdicts = map[store.Verdict]action_servicepb.Verdict{
	store.VerdictAllow: action_servicepb.Verdict_VERDICT_ALLOW,
	store.VerdictDeny:  action_servicepb.Verdict_VERDICT_DENY,
}

var cancellationOutcomes = map[store.CancellationOutcome]action_servicepb.CancellationOutcome{
	store.OutcomeCancelled:        action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_CANCELLED,
	store.OutcomeAlreadyCancelled: action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_ALREADY_CANCELLED,
	store.OutcomeAlreadyFinished:  action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_ALREADY_FINISHED,
	store.OutcomeTooLate:          action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_TOO_LATE,
}

func reversed[Stored, View comparable](views map[Stored]View) map[View]Stored {
	stored := make(map[View]Stored, len(views))
	for value, view := range views {
		stored[view] = value
	}
	return stored
}

var storedVerdicts = reversed(verdicts)

// lookup is a stored value's message form; a value the API has no form for is a stored request it cannot show.
func lookup[Stored comparable, View any](views map[Stored]View, field string, value Stored) (View, error) {
	view, known := views[value]
	if !known {
		return view, fmt.Errorf("%w: %s %v", errStoredRequest, field, value)
	}
	return view, nil
}

func timestamp(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func operator(principal store.OperatorPrincipal) *action_servicepb.Operator {
	return &action_servicepb.Operator{Issuer: principal.Issuer, Subject: principal.Subject}
}

// jsonView reads a stored JSON document into its message form.
func jsonView(field string, document json.RawMessage, view interface{ UnmarshalJSON([]byte) error }) error {
	if err := view.UnmarshalJSON(document); err != nil {
		return fmt.Errorf("%w: %s: %w", errStoredRequest, field, err)
	}
	return nil
}

func requestView(request store.ActionRequest) (*action_servicepb.ActionRequest, error) {
	if !actionstate.Valid(request.State) {
		return nil, fmt.Errorf("%w: state %q", errStoredRequest, request.State)
	}
	arguments := &structpb.Struct{}
	if err := jsonView("arguments", request.Arguments, arguments); err != nil {
		return nil, err
	}
	decision, err := decisionView(request.Decision)
	if err != nil {
		return nil, err
	}
	execution, err := executionView(request.Execution)
	if err != nil {
		return nil, err
	}
	view := &action_servicepb.ActionRequest{
		Id: request.ID.String(), IdempotencyKey: request.IdempotencyKey,
		Action:    &action_servicepb.ActionIdentity{Group: request.Action.Group, Name: request.Action.Name},
		Arguments: arguments, Title: request.Title, Description: request.Description,
		State: request.State, Version: request.Version,
		CreatedAt: timestamppb.New(request.CreatedAt), UpdatedAt: timestamppb.New(request.UpdatedAt),
		Decision: decision, Execution: execution,
	}
	if profile := request.ExecutionProfile; profile != nil {
		mode := action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_UNSPECIFIED
		switch profile.Mode {
		case store.ExecutionProfileCallerIdentity:
			mode = action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY
		case store.ExecutionProfileActionService:
			mode = action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE
		}
		view.ExecutionProfile = &action_servicepb.ExecutionProfile{
			Id: profile.ID, Title: profile.Title, Description: profile.Description, Mode: mode,
			PrincipalDescription: profile.PrincipalDescription, AuthorizationBasis: profile.AuthorizationBasis,
			RequiresOperatorDecision: profile.RequiresOperatorDecision,
		}
	}
	if attribution := request.Attribution; attribution != nil {
		view.DelegatingActor = &attribution.Actor
		switch provenance := attribution.Provenance.(type) {
		case store.SessionProvenance:
			view.Provenance = &action_servicepb.ActionRequest_SessionProvenance{SessionProvenance: &delegationpb.SessionProvenance{SessionId: provenance.SessionID.String()}}
		case store.ConnectionProvenance:
			view.Provenance = &action_servicepb.ActionRequest_ConnectionProvenance{ConnectionProvenance: &delegationpb.ConnectionProvenance{
				ConnectionId: provenance.ConnectionID.String(), GrantId: provenance.GrantID.String(),
			}}
		}
	}
	switch caller := request.Caller.(type) {
	case store.ServiceAccountCaller:
		view.Caller, view.CallerUid = caller.Account.Proto(), caller.UID
	case store.IdentityCaller:
		view.CallerIdentity = caller.Identity.Proto()
	case store.UnknownCaller:
		// A newer release's kind of caller: the receipt names none, as the field says.
	default:
		panic(fmt.Sprintf("unknown caller %T", caller))
	}
	return view, nil
}

func requestViews(requests []store.ActionRequest) ([]*action_servicepb.ActionRequest, error) {
	views := make([]*action_servicepb.ActionRequest, len(requests))
	for i, request := range requests {
		var err error
		if views[i], err = requestView(request); err != nil {
			return nil, err
		}
	}
	return views, nil
}

func decisionView(decision *store.Decision) (*action_servicepb.Decision, error) {
	if decision == nil {
		return nil, nil
	}
	verdict, err := lookup(verdicts, "verdict", decision.Verdict)
	if err != nil {
		return nil, err
	}
	view := &action_servicepb.Decision{
		Id: decision.ID.String(), Verdict: verdict,
		IdempotencyKey: decision.IdempotencyKey, DecidedAt: timestamppb.New(decision.DecidedAt),
	}
	switch decider := decision.Decider.(type) {
	case store.OperatorDecision:
		view.Decider = &action_servicepb.Decision_Operator{Operator: &action_servicepb.OperatorDecision{
			Operator: operator(decider.Operator), DecisionNote: decider.DecisionNote,
		}}
	case store.PolicyDecision:
		policy := &action_servicepb.PolicyDecision{
			ReasonCode: decider.ReasonCode, ReasonDescription: decider.ReasonDescription,
		}
		if decider.Evidence != nil {
			if policy.Evidence, err = decider.Evidence.Proto(); err != nil {
				return nil, fmt.Errorf("%w: policy evidence: %w", errStoredRequest, err)
			}
		}
		view.Decider = &action_servicepb.Decision_Policy{Policy: policy}
	default:
		return nil, fmt.Errorf("%w: decision has unknown decider %T", errStoredRequest, decider)
	}
	return view, nil
}

func executionView(execution *store.Execution) (*action_servicepb.Execution, error) {
	if execution == nil {
		return nil, nil
	}
	state, err := lookup(executionStates, "execution state", execution.State)
	if err != nil {
		return nil, err
	}
	view := &action_servicepb.Execution{
		Id: execution.ID.String(), State: state, CreatedAt: timestamppb.New(execution.CreatedAt),
		StartedAt: timestamp(execution.StartedAt), CompletedAt: timestamp(execution.CompletedAt),
		ReconciledAt: timestamp(execution.ReconciledAt), Error: execution.Error,
	}
	if execution.Result != nil {
		view.Result = &structpb.Value{}
		if err := jsonView("result", execution.Result, view.Result); err != nil {
			return nil, err
		}
	}
	return view, nil
}

func eventView(event store.Event) (*action_servicepb.ActionEvent, error) {
	if !actionstate.Valid(event.State) {
		return nil, fmt.Errorf("%w: event state %q", errStoredRequest, event.State)
	}
	if event.Sequence > math.MaxInt32 {
		return nil, fmt.Errorf("%w: event sequence %d", errStoredRequest, event.Sequence)
	}
	view := &action_servicepb.ActionEvent{Sequence: int32(event.Sequence), State: event.State, At: timestamppb.New(event.At)}
	err := validateActionActor(event.Actor)
	if err != nil {
		return nil, fmt.Errorf("%w: event actor: %w", errStoredRequest, err)
	}
	view.Actor = event.Actor
	return view, nil
}

// requestedStates reads a request's state filter; `ACTION_STATE_UNSPECIFIED` and a number the API does not
// define are malformed.
func requestedStates(states []action_servicepb.ActionState) ([]action_servicepb.ActionState, error) {
	for _, state := range states {
		if !actionstate.Valid(state) {
			return nil, invalidRequest("state %v is not an action state", state)
		}
	}
	return states, nil
}

func validateActionActor(actor *action_servicepb.Principal) error {
	if actor == nil {
		return nil
	}
	if caller := actor.GetCaller(); caller != nil && caller.GetNamespace() != "" && caller.GetName() != "" {
		if actor.CallerUid == nil || *actor.CallerUid != "" {
			return nil
		}
	}
	if identity := actor.GetCallerIdentity(); identity != nil && identity.GetName() != "" && identity.GetUid() != "" && actor.CallerUid == nil {
		return nil
	}
	if operator := actor.GetOperator(); operator != nil && operator.GetIssuer() != "" && operator.GetSubject() != "" && actor.CallerUid == nil {
		return nil
	}
	return fmt.Errorf("an Action actor needs a caller account, a caller Identity, or an operator issuer and subject")
}
