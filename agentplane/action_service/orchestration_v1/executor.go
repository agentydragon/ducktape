package orchestrationv1

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
)

// Executor launches Environments under service authority after an Action Decision.
// Launcher grants bind to the authenticated caller, never an Action argument.
type Executor struct {
	cleanupBudget time.Duration
	// group is the catalog key the group is configured under, which the launcher grants' rules name.
	group       string
	binding     catalog.OrchestrationBinding
	presets     map[string]Preset
	policy      policypb.PolicyServiceClient
	environment environmentpb.EnvironmentServiceClient
	inputs      contract.Inputs
}

// NewExecutor is the Executor of the group under key. environment serves binding.Namespace; policy reads, creates and
// deletes the Identities launched Sandboxes act as.
func NewExecutor(
	group string, binding catalog.OrchestrationBinding, policy policypb.PolicyServiceClient,
	environment environmentpb.EnvironmentServiceClient,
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
		group: group, binding: binding, presets: presets, policy: policy, environment: environment,
		inputs: inputs, cleanupBudget: directWait - time.Second,
	}, nil
}

// SupportsExecutionProfile reports the authority modes this executor actually applies.
func (e *Executor) SupportsExecutionProfile(action string, mode executionprofile.Mode) bool {
	return mode == executionprofile.ActionService && action == contract.ActionLaunchSandbox
}

func (e *Executor) Actions() map[string]catalog.ActionDefinition {
	return e.inputs.Actions()
}

// Execute makes one attempt at request, holding the lease for as long as the attempt takes: a few EnvironmentService,
// and PolicyService calls, each bounded by its client.
func (e *Executor) Execute(ctx context.Context, request store.ExecutionRequest, lease *worker.Lease) (store.ExecutionOutcome, error) {
	return worker.Hold(ctx, lease, func(ctx context.Context) (store.ExecutionOutcome, error) {
		return e.attempt(ctx, request)
	})
}

// attempt is one attempt at request. A refusal is a failed Execution with its reason; only an outcome this cannot
// characterise is an error.
func (e *Executor) attempt(ctx context.Context, request store.ExecutionRequest) (store.ExecutionOutcome, error) {
	return serviceexec.Attempt(ctx, request, e.executionBackend, dispatch)
}

func (e *Executor) executionBackend(ctx context.Context, request store.ExecutionRequest) (context.Context, *Executor, error) {
	if profile := request.ExecutionProfile; profile != nil && !e.SupportsExecutionProfile(request.Action.Name, profile.Mode) {
		return nil, nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "this Action does not support the selected execution profile")
	}
	return ctx, e, nil
}

// TODO: Separate preset discovery from launch. Give the preset owner a ListLaunchPresets
// RPC and generate the read Action from it. Keep Identity creation, grants, Environment
// creation and cleanup under one launch operation before generating its Action.
func dispatch(ctx context.Context, request store.ExecutionRequest, e *Executor) (any, error) {
	action := request.Action.Name
	switch action {
	case contract.ActionListLaunchPresets:
		return run(ctx, request, e.inputs.ListLaunchPresets, func(context.Context, contract.NoArgs) (PresetList, error) {
			return PresetList{Presets: e.presets}, nil
		})
	case contract.ActionLaunchSandbox:
		return run(ctx, request, e.inputs.LaunchEnvironment, func(ctx context.Context, args contract.LaunchArgs) (Launched, error) {
			return e.launch(ctx, request.Caller, args)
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
