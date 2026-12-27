package coordinator

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	runtimecontrol "github.com/agentydragon/ducktape/agentplane/env/runtime/control"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/lifecycle"
	environmentruntimestatepb "github.com/agentydragon/ducktape/agentplane/proto/environmentruntimestatepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// suspensionAdmission is guarded by Runtime.mu. A prepared checkpoint closes
// new work without sealing Sessions. Release retains its generation as a tombstone.
type suspensionAdmission struct {
	generation      int64
	idleSinceMicros *int64
}

func (s suspensionAdmission) prepared() bool { return s.idleSinceMicros != nil }

// PrepareSuspend closes only new admission. The controller must commit a
// dispatch-fencing attempt before calling it, and may checkpoint RAM only after
// this call succeeds. The gate is separate from lifecycle admissionOpen so a
// same-incarnation WatchState adoption cannot reopen it before the checkpoint.
func (r *Runtime) PrepareSuspend(ctx context.Context, request *environmentruntimepb.PrepareSuspendRequest) (*environmentruntimepb.PrepareSuspendResponse, error) {
	if request == nil || request.Generation <= 0 || request.IfIdleSince == nil || request.IfIdleSince.CheckValid() != nil {
		return nil, status.Error(codes.InvalidArgument, "positive generation and valid if_idle_since are required")
	}
	idleSinceMicros := request.IfIdleSince.AsTime().UnixMicro()
	err := r.control.Admit(ctx, func(authorization *runtimecontrol.Authorization) error {
		incarnation := authorization.IncarnationUID()
		r.mu.Lock()
		prepared, err := r.checkPrepareSuspendLocked(incarnation, request.Generation, idleSinceMicros)
		r.mu.Unlock()
		if prepared || err != nil {
			return err
		}
		// facts() enters r.mu and may read the lifecycle state. The authorization remains
		// current through this callback; a new admission still clears idleSince.
		facts, err := r.facts()
		if err != nil {
			return err
		}
		return r.commitSuspend(incarnation, request.Generation, idleSinceMicros, facts)
	})
	if err != nil {
		return nil, err
	}
	return &environmentruntimepb.PrepareSuspendResponse{}, nil
}

// Recheck the generation under the same lock that commits the observation.
// Another PrepareSuspend may have won while we collected facts.
func (r *Runtime) commitSuspend(incarnation string, generation, idleSinceMicros int64, facts *environmentruntimestatepb.EnvironmentRuntimeFacts) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if prepared, err := r.checkPrepareSuspendLocked(incarnation, generation, idleSinceMicros); prepared || err != nil {
		return err
	}
	if facts.IdleSince == nil || facts.IdleSince.AsTime().UnixMicro() != idleSinceMicros || len(facts.AutosuspendBlockers) != 0 ||
		r.activeAdmissions != 0 || len(r.execCalls) != 0 || r.executionOwner.recovering() ||
		r.idleSince == nil || r.idleSince.AsTime().UnixMicro() != idleSinceMicros {
		return status.Error(codes.Aborted, "the Sandbox is busy or its idle_since differs")
	}
	r.suspension = suspensionAdmission{generation: generation, idleSinceMicros: &idleSinceMicros}
	r.changedLocked()
	return nil
}

// A matching prepared attempt is already complete. Only a fresh generation
// with no prepared checkpoint may proceed to the idle check and commit.
func (r *Runtime) checkPrepareSuspendLocked(incarnation string, generation, idleSinceMicros int64) (bool, error) {
	if incarnation != r.desired.IncarnationUID || r.closing || r.failureErr != nil || !r.startupComplete || !r.admissionOpen || r.desired.Mode != lifecycle.Running {
		return false, status.Error(codes.Unavailable, "environment Runtime is unavailable for suspension")
	}
	current := r.suspension
	switch {
	case generation < current.generation:
		return false, status.Error(codes.Aborted, "suspension generation is stale")
	case generation == current.generation:
		if current.prepared() && idleSinceMicros == *current.idleSinceMicros {
			return true, nil
		}
		return false, status.Error(codes.Aborted, "suspension generation was released or changed")
	case current.prepared():
		return false, status.Error(codes.Aborted, "another suspension is prepared")
	default:
		return false, nil
	}
}

// ResumeAdmission is also the generation tombstone. A delayed PrepareSuspend
// for a released attempt cannot close admission after the guest resumes.
func (r *Runtime) ResumeAdmission(ctx context.Context, request *environmentruntimepb.ResumeAdmissionRequest) (*environmentruntimepb.ResumeAdmissionResponse, error) {
	if request == nil || request.Generation <= 0 {
		return nil, status.Error(codes.InvalidArgument, "positive generation is required")
	}
	err := r.control.Admit(ctx, func(authorization *runtimecontrol.Authorization) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if authorization.IncarnationUID() != r.desired.IncarnationUID || r.closing || r.failureErr != nil || !r.startupComplete {
			return status.Error(codes.Unavailable, "environment Runtime is unavailable for admission resume")
		}
		if request.Generation < r.suspension.generation {
			return status.Error(codes.Aborted, "suspension generation is stale")
		}
		r.suspension = suspensionAdmission{generation: request.Generation}
		// A resumed guest or aborted attempt starts a new idle period.
		r.idleSince = nil
		r.changedLocked()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &environmentruntimepb.ResumeAdmissionResponse{}, nil
}
