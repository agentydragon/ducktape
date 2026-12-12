package orchestrationv1

import (
	"context"
	"encoding/json"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
)

// Executor runs one orchestration_v1 group's Actions in this process. Its broker route uses this service's own
// authority over Environments through EnvironmentService, PolicySets and Identities through PolicyService, the Session
// Dispatcher and the History Service. Supported caller_identity profiles forward the authenticated caller Identity
// and Action provenance to EnvironmentService, the Session Dispatcher and the History Service. Either route reaches
// those services only after the operator's or a rule's Decision. Launcher grants are bound to ExecutionRequest.Caller,
// which the authenticated admission path sets and no argument can reach.
type Executor struct {
	launchAdmission *catalog.ActionDefinition
	// group is the catalog key the group is configured under, which the launcher grants' rules name.
	group             string
	binding           catalog.OrchestrationBinding
	presets           map[string]Preset
	policy            policypb.PolicyServiceClient
	environment       environmentpb.EnvironmentServiceClient
	dispatcher        dispatcherpb.SessionDispatcherClient
	history           historypb.HistoryServiceClient
	callerEnvironment environmentpb.EnvironmentServiceClient
	callerDispatcher  dispatcherpb.SessionDispatcherClient
	callerHistory     historypb.HistoryServiceClient
	inputs            contract.Inputs
	readBudget        time.Duration
}

// NewExecutor is the Executor of the group under key. environment serves binding.Namespace; policy reads, creates and
// deletes the Identities launched Sandboxes act as.
func NewExecutor(
	group string, binding catalog.OrchestrationBinding, policy policypb.PolicyServiceClient,
	environment environmentpb.EnvironmentServiceClient, dispatcher dispatcherpb.SessionDispatcherClient,
	history historypb.HistoryServiceClient, directWait, patternBudget time.Duration,
) (*Executor, error) {
	return NewExecutorWithProfiles(group, binding, policy, environment, dispatcher, history, nil, nil, nil, directWait, patternBudget)
}

// NewExecutorWithProfiles also receives delegated peers for caller_identity Actions. Existing brokered
// operations continue to use the service peers above unless the request selects caller_identity.
func NewExecutorWithProfiles(
	group string, binding catalog.OrchestrationBinding, policy policypb.PolicyServiceClient,
	environment environmentpb.EnvironmentServiceClient, dispatcher dispatcherpb.SessionDispatcherClient,
	history historypb.HistoryServiceClient, callerEnvironment environmentpb.EnvironmentServiceClient,
	callerDispatcher dispatcherpb.SessionDispatcherClient, callerHistory historypb.HistoryServiceClient,
	directWait, patternBudget time.Duration,
) (*Executor, error) {
	presets, err := parsePresets(binding.Presets)
	if err != nil {
		return nil, err
	}
	inputs, err := contract.NewInputs(patternBudget)
	if err != nil {
		return nil, err
	}
	return &Executor{
		group: group, binding: binding, presets: presets, policy: policy, environment: environment, dispatcher: dispatcher, history: history,
		callerEnvironment: callerEnvironment, callerDispatcher: callerDispatcher, callerHistory: callerHistory,
		inputs: inputs, readBudget: directWait - time.Second,
	}, nil
}

var callerIdentityActions = map[string]struct{}{
	contract.ActionCreateSession: {}, contract.ActionSubmitInput: {}, contract.ActionInterruptTurn: {},
	contract.ActionChangeModel: {}, contract.ActionChangeReasoningEffort: {}, contract.ActionGetSession: {},
	contract.ActionListSessions: {}, contract.ActionReadTurns: {}, contract.ActionWaitForTurn: {},
}

// SupportsExecutionProfile reports the authority modes this executor actually applies.
func (e *Executor) SupportsExecutionProfile(action string, mode executionprofile.Mode) bool {
	if action == contract.ActionListLaunchPresets {
		return false
	}
	switch mode {
	case executionprofile.ActionService:
		return true
	case executionprofile.CallerIdentity:
		_, supported := callerIdentityActions[action]
		return supported
	default:
		return false
	}
}

type backendClients struct {
	environment    environmentpb.EnvironmentServiceClient
	dispatcher     dispatcherpb.SessionDispatcherClient
	history        historypb.HistoryServiceClient
	callerIdentity *identitypb.Identity
}

func (e *Executor) executionBackend(ctx context.Context, request store.ExecutionRequest) (context.Context, backendClients, error) {
	service := backendClients{environment: e.environment, dispatcher: e.dispatcher, history: e.history}
	if request.ExecutionProfile == nil || request.ExecutionProfile.Mode == executionprofile.ActionService {
		if request.ExecutionProfile != nil && !e.SupportsExecutionProfile(request.Action.Name, executionprofile.ActionService) {
			return nil, backendClients{}, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "this Action does not support an action_service profile")
		}
		return ctx, service, nil
	}
	if request.ExecutionProfile.Mode != executionprofile.CallerIdentity || !e.SupportsExecutionProfile(request.Action.Name, executionprofile.CallerIdentity) {
		return nil, backendClients{}, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "this Action does not support the selected execution profile")
	}
	if e.callerEnvironment == nil || e.callerDispatcher == nil || e.callerHistory == nil {
		return nil, backendClients{}, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "the selected caller_identity profile is not configured")
	}
	if request.RequestID == uuid.Nil || request.ExecutionID == uuid.Nil {
		return nil, backendClients{}, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CALLER_IDENTITY_UNAVAILABLE, "the Action correlation identity is incomplete")
	}
	caller, ok := request.Caller.(store.IdentityCaller)
	if !ok || caller.Identity.Name == "" || caller.Identity.UID == "" {
		return nil, backendClients{}, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CALLER_IDENTITY_UNAVAILABLE, "caller_identity profiles require a complete authenticated Identity caller")
	}
	envelope := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: caller.Identity.Name, Uid: caller.Identity.UID}},
		Provenance: &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{
			RequestId: request.RequestID.String(), ExecutionId: request.ExecutionID.String(),
		}},
	}
	delegated, err := workloadgrpc.WithDelegation(ctx, envelope)
	if err != nil {
		return nil, backendClients{}, err
	}
	return delegated, backendClients{
		environment: e.callerEnvironment, dispatcher: e.callerDispatcher, history: e.callerHistory,
		callerIdentity: &identitypb.Identity{Name: caller.Identity.Name, Uid: caller.Identity.UID},
	}, nil
}

// Actions returns the contracts for new admissions.
func (e *Executor) Actions() map[string]catalog.ActionDefinition {
	actions := e.inputs.Actions()
	if e.launchAdmission != nil {
		actions[contract.ActionLaunchSandbox] = *e.launchAdmission
	}
	return actions
}

// ConfigureAdmission restricts new launcher grants before catalog publication.
func (e *Executor) ConfigureAdmission(patternBudget time.Duration, hidden map[string]struct{}) error {
	input, err := e.inputs.LaunchForAdmission(patternBudget, hidden)
	if err != nil {
		return err
	}
	definition := input.Definition()
	e.launchAdmission = &definition
	return nil
}

// Execute makes one attempt at request, holding the lease for as long as the attempt takes: a few EnvironmentService,
// PolicyService, Session Dispatcher and History Service calls, each bounded by its client.
func (e *Executor) Execute(ctx context.Context, request store.ExecutionRequest, lease *worker.Lease) (store.ExecutionOutcome, error) {
	return worker.Hold(ctx, lease, func(ctx context.Context) (store.ExecutionOutcome, error) {
		return e.attempt(ctx, request)
	})
}

// attempt is one attempt at request. A refusal is a failed Execution with its reason; only an outcome this cannot
// characterise is an error.
func (e *Executor) attempt(ctx context.Context, request store.ExecutionRequest) (store.ExecutionOutcome, error) {
	return serviceexec.Attempt(ctx, request, e.executionBackend, e.dispatch)
}

func (e *Executor) dispatch(ctx context.Context, request store.ExecutionRequest, backend backendClients) (any, error) {
	action := request.Action.Name
	switch action {
	case contract.ActionListLaunchPresets:
		return run(ctx, request, e.inputs.ListLaunchPresets, func(context.Context, contract.NoArgs) (PresetList, error) {
			return PresetList{Presets: e.presets}, nil
		})
	case contract.ActionLaunchSandbox:
		return run(ctx, request, e.inputs.LaunchSandbox, func(ctx context.Context, args contract.LaunchArgs) (Launched, error) {
			return e.launch(ctx, request.Caller, args)
		})
	case contract.ActionCreateSession:
		return run(ctx, request, e.inputs.CreateSession, func(ctx context.Context, args contract.CreateSessionArgs) (json.RawMessage, error) {
			return e.createSession(ctx, backend, request.Caller, args)
		})
	case contract.ActionSubmitInput:
		return run(ctx, request, e.inputs.SubmitInput, func(ctx context.Context, args contract.SubmitInputArgs) (json.RawMessage, error) {
			return e.submitInput(ctx, backend, args)
		})
	case contract.ActionInterruptTurn:
		return run(ctx, request, e.inputs.InterruptTurn, func(ctx context.Context, args contract.InterruptTurnArgs) (json.RawMessage, error) {
			return e.interruptTurn(ctx, backend, args)
		})
	case contract.ActionChangeModel:
		return run(ctx, request, e.inputs.ChangeModel, func(ctx context.Context, args contract.ChangeModelArgs) (json.RawMessage, error) {
			return e.changeModel(ctx, backend, args)
		})
	case contract.ActionChangeReasoningEffort:
		return run(ctx, request, e.inputs.ChangeReasoningEffort, func(ctx context.Context, args contract.ChangeReasoningEffortArgs) (json.RawMessage, error) {
			return e.changeReasoningEffort(ctx, backend, args)
		})
	case contract.ActionReadTurns:
		return run(ctx, request, e.inputs.ReadTurns, func(ctx context.Context, args contract.ReadTurnsArgs) (Turns, error) {
			return e.readTurns(ctx, backend, args)
		})
	case contract.ActionWaitForTurn:
		return run(ctx, request, e.inputs.WaitForTurn, func(ctx context.Context, args contract.WaitForTurnArgs) (TurnWait, error) {
			return e.waitForTurn(ctx, backend, args)
		})
	case contract.ActionGetSession:
		return run(ctx, request, e.inputs.GetSession, func(ctx context.Context, args contract.SessionTarget) (SessionState, error) {
			return e.getSession(ctx, backend, args)
		})
	case contract.ActionListSessions:
		return run(ctx, request, e.inputs.ListSessions, func(ctx context.Context, args contract.ListSessionsArgs) (SessionList, error) {
			return e.listSessions(ctx, backend, args)
		})
	default:
		// The catalog admitted it, so this is a roster that grew without a branch here.
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "this executor has no %q", action)
	}
}

// run decodes the request's arguments with input and succeeds with what act answers for them.
func run[Args, Result any](
	ctx context.Context, request store.ExecutionRequest, input catalog.Input[Args], act func(context.Context, Args) (Result, error),
) (any, error) {
	args, err := input.Decode(ctx, request.Arguments)
	if err != nil {
		return nil, err
	}
	return act(ctx, args)
}
