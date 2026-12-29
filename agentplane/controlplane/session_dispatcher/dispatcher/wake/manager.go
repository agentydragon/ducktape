// Package wake executes Dispatcher automatic wake against a caller budget.
package wake

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type Executor interface {
	WakeEnvironment(context.Context, *environmentpb.WakeEnvironmentRequest, ...grpc.CallOption) (*environmentpb.WakeEnvironmentResponse, error)
}
type atomicExecutor interface {
	WakeWithDebit(context.Context, *environmentpb.WakeEnvironmentRequest, func(context.Context, *sql.Tx) error) (*environmentpb.WakeEnvironmentResponse, error)
}
type sharedBudget interface {
	Debit(context.Context, *sql.Tx, WakeBudgetKey, string, int64) (time.Duration, error)
}
type attemptResult struct {
	response           *environmentpb.WakeEnvironmentResponse
	delay              time.Duration
	budgetErr, wakeErr error
}

type Manager struct {
	namespace string
	attempt   func(context.Context, *environmentpb.WakeEnvironmentRequest, WakeBudgetKey, int64) attemptResult
}

// NewManager reserves before calling a standalone EnvironmentService.
func NewManager(environments Executor, namespace string, budget WakeBudget) (*Manager, error) {
	if environments == nil || namespace == "" || budget == nil {
		return nil, errors.New("EnvironmentService client, Environment namespace and wake budget are required")
	}
	return &Manager{namespace: namespace, attempt: func(ctx context.Context, request *environmentpb.WakeEnvironmentRequest, key WakeBudgetKey, next int64) attemptResult {
		delay, err := budget.ReserveWakeAttempt(ctx, key, request.GetEnvironmentUid(), next)
		if err != nil || delay > 0 {
			return attemptResult{delay: delay, budgetErr: err}
		}
		response, wakeErr := environments.WakeEnvironment(ctx, request)
		return attemptResult{response: response, wakeErr: wakeErr}
	}}, nil
}

// NewAtomicManager debits only inside the guarded generation write.
func NewAtomicManager(executor atomicExecutor, namespace string, budget sharedBudget) (*Manager, error) {
	if executor == nil || namespace == "" || budget == nil {
		return nil, errors.New("local executor, Environment namespace and shared wake budget are required")
	}
	return &Manager{namespace: namespace, attempt: func(ctx context.Context, request *environmentpb.WakeEnvironmentRequest, key WakeBudgetKey, next int64) attemptResult {
		var delay time.Duration
		var err error
		response, wakeErr := executor.WakeWithDebit(ctx, request, func(ctx context.Context, tx *sql.Tx) error {
			delay, err = budget.Debit(ctx, tx, key, request.GetEnvironmentUid(), next)
			if delay > 0 {
				return errors.New("wake budget exhausted")
			}
			return err
		})
		return attemptResult{response: response, delay: delay, budgetErr: err, wakeErr: wakeErr}
	}}, nil
}

// RequestWake charges the guarded generation write on shared stores. Standalone
// clients first reserve the attempt for that generation. A failed call is a FAILED assessment the caller retries:
// a repeat cannot wake twice, since Environments writes only at the expected generation and leaves a woken Environment
// alone. Only the end of ctx leaves the outcome unknown.
func (s *Manager) RequestWake(ctx context.Context, request *environmentpb.WakeEnvironmentRequest, budgetName string) (*environmentlifecyclepb.WakeAssessment, error) {
	key, err := s.budgetKey(request, budgetName)
	if err != nil {
		return nil, err
	}
	generation := request.GetExpectedWakeGeneration()
	if generation < 0 || generation == math.MaxInt64 {
		return nil, fmt.Errorf("expected wake generation %d cannot advance", generation)
	}
	result := s.attempt(ctx, request, key, generation+1)
	err, delay := result.budgetErr, result.delay
	if errors.Is(err, ErrTargetGone) {
		result := observed(environmentlifecyclepb.WakeState_WAKE_STATE_FAILED, environmentlifecyclepb.WakeReason_WAKE_REASON_DELETING, generation)
		result.Error = status.New(codes.NotFound, "Environment is deleting or absent").Proto()
		return result, nil
	}
	if err != nil {
		return failed(generation, status.New(codes.Unavailable, "shared wake budget is unavailable")), nil
	}
	if delay > 0 {
		result := observed(environmentlifecyclepb.WakeState_WAKE_STATE_RATE_LIMITED, environmentlifecyclepb.WakeReason_WAKE_REASON_WAKE_BUDGET_EXHAUSTED, generation)
		result.RetryAt = timestamppb.New(result.GetObservedAt().AsTime().Add(delay))
		return result, nil
	}
	if wakeErr := result.wakeErr; wakeErr != nil {
		if ctx.Err() != nil {
			return nil, wakeErr
		}
		return failed(generation, status.Convert(wakeErr)), nil
	}
	return result.response.GetWake(), nil
}

func (s *Manager) budgetKey(request *environmentpb.WakeEnvironmentRequest, budgetName string) (WakeBudgetKey, error) {
	switch requester := request.GetRequester().(type) {
	case *environmentpb.WakeEnvironmentRequest_RequesterIdentityUid:
		return WakeBudgetKey{Namespace: s.namespace, Name: budgetName, UID: requester.RequesterIdentityUid}, nil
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
