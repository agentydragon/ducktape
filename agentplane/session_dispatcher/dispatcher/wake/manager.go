// Package wake executes Dispatcher automatic wake: it reserves the requester's shared wake budget, then asks
// EnvironmentService to wake the Sandbox at the generation that reservation is for.
package wake

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type Manager struct {
	environments environmentpb.EnvironmentServiceClient
	// namespace is the Sandbox namespace, which also scopes Identity budgets.
	namespace string
	budget    WakeBudget
}

func NewManager(environments environmentpb.EnvironmentServiceClient, namespace string, budget WakeBudget) (*Manager, error) {
	if environments == nil || namespace == "" || budget == nil {
		return nil, errors.New("EnvironmentService client, Sandbox namespace and shared wake budget are required")
	}
	return &Manager{environments: environments, namespace: namespace, budget: budget}, nil
}

// RequestWake reserves the requester's attempt to advance the request's expected generation, then asks Environments
// to wake only while the Sandbox is still at that generation. A failed call is a FAILED assessment the caller retries:
// a repeat cannot wake twice, since Environments writes only at the expected generation and leaves a woken Sandbox
// alone. Only the end of ctx leaves the outcome unknown.
func (s *Manager) RequestWake(ctx context.Context, request *environmentpb.WakeEnvironmentRequest) (*environmentlifecyclepb.WakeAssessment, error) {
	key, err := s.budgetKey(request)
	if err != nil {
		return nil, err
	}
	generation := request.GetExpectedWakeGeneration()
	if generation < 0 || generation == math.MaxInt64 {
		return nil, fmt.Errorf("expected wake generation %d cannot advance", generation)
	}
	delay, err := s.budget.ReserveWakeAttempt(ctx, key, request.GetTarget().GetUid(), generation+1)
	if err != nil {
		return failed(generation, status.New(codes.Unavailable, "shared wake budget is unavailable")), nil
	}
	if delay > 0 {
		result := observed(environmentlifecyclepb.WakeState_WAKE_STATE_RATE_LIMITED, environmentlifecyclepb.WakeReason_WAKE_REASON_WAKE_BUDGET_EXHAUSTED, generation)
		result.RetryAt = timestamppb.New(result.GetObservedAt().AsTime().Add(delay))
		return result, nil
	}
	// The shared budget uses the retained name for compatibility with older
	// writers. Only the two immutable selectors cross the service boundary.
	wake := &environmentpb.WakeEnvironmentRequest{Environment: &environmentpb.EnvironmentSelector{Uid: request.GetTarget().GetUid()}, ExpectedWakeGeneration: generation, Requester: request.GetRequester()}
	if id := request.GetIdentity(); id != nil {
		wake.Requester = &environmentpb.WakeEnvironmentRequest_RequesterIdentity{RequesterIdentity: &identitypb.IdentitySelector{Uid: id.GetUid()}}
	}
	response, err := s.environments.WakeEnvironment(ctx, wake)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		return failed(generation, status.Convert(err)), nil
	}
	return response.GetWake(), nil
}

func (s *Manager) budgetKey(request *environmentpb.WakeEnvironmentRequest) (WakeBudgetKey, error) {
	switch requester := request.GetRequester().(type) {
	case *environmentpb.WakeEnvironmentRequest_Identity:
		return WakeBudgetKey{Namespace: s.namespace, Name: requester.Identity.GetName(), UID: requester.Identity.GetUid()}, nil
	case *environmentpb.WakeEnvironmentRequest_ServiceSpiffeId:
		return WakeBudgetKey{ServiceSPIFFEID: requester.ServiceSpiffeId}, nil
	default:
		return WakeBudgetKey{}, errors.New("wake requester is required")
	}
}

func observed(state environmentlifecyclepb.WakeState, reason environmentlifecyclepb.WakeReason, generation int64) *environmentlifecyclepb.WakeAssessment {
	return &environmentlifecyclepb.WakeAssessment{
		State: state, Reason: reason, ObservedAt: timestamppb.New(time.Now().UTC()), TargetGeneration: proto.Int64(generation),
	}
}

func failed(generation int64, cause *status.Status) *environmentlifecyclepb.WakeAssessment {
	result := observed(environmentlifecyclepb.WakeState_WAKE_STATE_FAILED, environmentlifecyclepb.WakeReason_WAKE_REASON_BACKEND_STATE_UNAVAILABLE, generation)
	result.Error = cause.Proto()
	return result
}
