// Package lifecycle contains backend-neutral admission and convergence policy.
package lifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/compute"
)

var ErrIncompleteObservation = errors.New("compute backend returned an incomplete observation")

type Engine struct {
	Compute compute.Compute
}

// Validate checks the pinned profile's complete requirements without observing or mutating a backend.
func (e Engine) Validate(ctx context.Context, profile compute.ProfileRevision, requirements compute.Requirements) error {
	if requirements.Control == compute.ControlEnrolledOnly {
		return requirements.Validate(nil)
	}
	if e.Compute == nil {
		return compute.ErrComputeUnavailable
	}
	if profile.UID == "" || profile.Revision == "" {
		return errors.New("compute profile revision must be pinned")
	}
	capabilities, err := e.Compute.Capabilities(ctx, profile)
	if err != nil {
		return fmt.Errorf("read compute capabilities: %w", err)
	}
	return requirements.Validate(&capabilities)
}

// Reconcile validates the full profile requirement before observing or mutating a backend, then
// delegates one idempotent step. Enrolled-only Environments never acquire compute or storage authority.
func (e Engine) Reconcile(ctx context.Context, profile compute.ProfileRevision, requirements compute.Requirements, intent compute.Intent) (compute.Progress, error) {
	if intent.Assignment.EnvironmentUID == "" || intent.Assignment.Installation == "" || intent.Assignment.Epoch == "" {
		return compute.Progress{}, errors.New("compute assignment must be fully pinned")
	}
	switch intent.Goal {
	case compute.GoalRunning, compute.GoalSuspended, compute.GoalRemoved:
	default:
		return compute.Progress{}, errors.New("compute lifecycle goal is invalid")
	}
	if intent.Preserve != requirements.Continuity {
		return compute.Progress{}, errors.New("compute intent continuity differs from profile requirements")
	}
	if requirements.Control == compute.ControlEnrolledOnly {
		if err := e.Validate(ctx, profile, requirements); err != nil {
			return compute.Progress{Kind: compute.ProgressBlocked, Reason: "UnsupportedLifecycle", Message: err.Error()}, nil
		}
		if intent.Goal == compute.GoalRunning {
			return compute.Progress{Kind: compute.ProgressWaiting, Reason: "AwaitingEnrolledRuntime", Message: "the enrolled Runtime manages its own compute lifecycle"}, nil
		}
		return compute.Progress{Kind: compute.ProgressBlocked, Reason: "ExternalLifecycle", Message: "the enrolled host owns suspend and removal"}, nil
	}
	if err := e.Validate(ctx, profile, requirements); err != nil {
		if errors.Is(err, compute.ErrUnsupportedLifecycle) {
			return compute.Progress{Kind: compute.ProgressBlocked, Reason: "UnsupportedLifecycle", Message: err.Error()}, nil
		}
		var unavailable *compute.WorkloadTypeUnavailableError
		if errors.As(err, &unavailable) {
			return compute.Progress{Kind: compute.ProgressBlocked, Reason: unavailable.Reason, Message: unavailable.Error()}, nil
		}
		return compute.Progress{}, err
	}
	state, err := e.Compute.Observe(ctx, intent.Assignment)
	if err != nil {
		return compute.Progress{}, fmt.Errorf("observe compute assignment: %w", err)
	}
	if state.Assignment != intent.Assignment {
		return compute.Progress{}, ErrIncompleteObservation
	}
	// Only the backend can decide whether an observation is sufficient for an
	// action or whether it has converged. Unknown inventory never implies Absent;
	// Reconcile remains idempotent and may report that it needs more evidence.
	return e.Compute.Reconcile(ctx, intent)
}
