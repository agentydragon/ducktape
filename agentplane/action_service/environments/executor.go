package environments

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/environments/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type executor struct{ inputs contract.Inputs }

func NewExecutor(delegated, service serviceexec.Peers, patternBudget time.Duration) (*serviceexec.Executor, error) {
	inputs, err := contract.NewInputs(patternBudget)
	if err != nil {
		return nil, err
	}
	e := executor{inputs: inputs}
	return serviceexec.New(delegated, service, RequiredServicePeers, inputs.EnvironmentActions(), e.dispatch), nil
}

func RequiredServicePeers(action string) serviceexec.ServicePeerRequirements {
	switch action {
	case contract.ActionListEnvironments, contract.ActionGetEnvironment, contract.ActionResumeEnvironment:
		return serviceexec.ServicePeerRequirements{Environment: true}
	}
	return serviceexec.ServicePeerRequirements{}
}

func (e *executor) dispatch(ctx context.Context, request store.ExecutionRequest, peers serviceexec.SelectedPeers) (any, error) {
	switch request.Action.Name {
	case contract.ActionListEnvironments:
		args, err := e.inputs.ListEnvironments.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		var pageToken string
		if args.PageToken != nil {
			pageToken = *args.PageToken
		}
		response, err := peers.Environment.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{Limit: uint32(args.Limit), PageToken: pageToken})
		if err != nil {
			return nil, serviceexec.ReadFailure("Environment Service", err)
		}
		return serviceexec.ProtoResult(response)
	case contract.ActionResumeEnvironment:
		args, err := e.inputs.ResumeEnvironment.Decode(ctx, request.Arguments)
		if err != nil {
			return nil, err
		}
		resume := &environmentpb.ResumeEnvironmentRequest{ResumeToken: args.ResumeToken}
		resume.Environment, resume.Target = selection(args.Target)
		response, err := peers.Environment.ResumeEnvironment(ctx, resume)
		if err != nil {
			return nil, resumeWriteFailure(err)
		}
		return serviceexec.ProtoResult(response)
	case contract.ActionGetEnvironment:
		return e.getEnvironment(ctx, request, peers)
	default:
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "this executor does not expose %q", request.Action.Name)
	}
}

func selection(target contract.TargetRef) (*environmentpb.EnvironmentSelector, *identitypb.EnvironmentTarget) {
	if target.Namespace == "" && target.Name == "" {
		return &environmentpb.EnvironmentSelector{Uid: target.UID}, nil
	}
	return nil, &identitypb.EnvironmentTarget{Namespace: target.Namespace, Name: target.Name, Uid: target.UID}
}

func Descriptor(ctx context.Context, p serviceexec.SelectedPeers, target contract.TargetRef) (*environmentpb.EnvironmentDescriptor, error) {
	selector, legacy := selection(target)
	response, err := p.Environment.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{Environment: selector, Target: legacy})
	if status.Code(err) == codes.NotFound {
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_TARGET_NOT_FOUND, "the exact environment incarnation is no longer available")
	}
	if err != nil {
		return nil, serviceexec.ReadFailure("Environment Service", err)
	}
	if p.Service {
		confirmed := response.GetTarget()
		if confirmed.GetNamespace() == "" || confirmed.GetName() == "" || target.Namespace != "" && confirmed.GetNamespace() != target.Namespace || target.Name != "" && confirmed.GetName() != target.Name || confirmed.GetUid() != target.UID {
			return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_TARGET_NOT_FOUND, "the Environment Service did not confirm the exact target incarnation")
		}
	}
	return response, nil
}

func (e *executor) getEnvironment(ctx context.Context, request store.ExecutionRequest, peers serviceexec.SelectedPeers) (any, error) {
	args, err := e.inputs.GetEnvironment.Decode(ctx, request.Arguments)
	if err != nil {
		return nil, err
	}
	response, err := Descriptor(ctx, peers, args.Target)
	if err != nil {
		return nil, err
	}
	return serviceexec.ProtoResult(response)
}

// resumeWriteFailure keeps the lifecycle protobuf details that explain a denial, a bounded retry, or an uncertain
// mutation. A serviceexec.Refusal is a failed Execution; an unclassified status keeps the worker's execution_unknown semantics.
func resumeWriteFailure(err error) error {
	converted := status.Convert(err)
	classified := serviceexec.WriteFailure("Environment Service", err)
	resume := &action_servicepb.ResumeFailure{GrpcCode: code.Code(converted.Code())}
	failure := &action_servicepb.ExecutionError{Detail: &action_servicepb.ExecutionError_Resume{Resume: resume}}
	state := store.ExecutionFailed
	var refused *serviceexec.Refusal
	if errors.As(classified, &refused) {
		failure.Kind, failure.Message = refused.Kind, refused.Message
	} else {
		state = store.ExecutionUnknown
		failure.Kind = action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_EXECUTION_OUTCOME_UNKNOWN
		failure.Message = "resume outcome is unknown; not replayed"
	}
	for _, detail := range converted.Details() {
		switch typed := detail.(type) {
		case *environmentlifecyclepb.ResumeEligibility:
			resume.ResumeEligibility = typed
		case *environmentlifecyclepb.WakeAssessment:
			resume.WakeAssessment = typed
		}
	}
	return &serviceexec.OutcomeError{Outcome: store.ExecutionOutcome{State: state, Error: failure}}
}
