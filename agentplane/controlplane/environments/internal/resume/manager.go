// Package resume implements EnvironmentService explicit resume and executor-reserved automatic wake.
// Neither holds an automatic-wake budget.
package resume

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Manager owns explicit-resume and WakeEnvironment RPC handling. The wake executor that calls
// WakeEnvironment owns the automatic-wake budget.
type Manager struct{ policy *lifecycle.Policy }

func (s Manager) WithWakeRecords(records lifecycle.Records) *Manager {
	s.policy = s.policy.WithWakeRecords(records)
	return &s
}

func NewManager(options lifecycle.Options) (*Manager, error) {
	policy, err := lifecycle.NewPolicy(options)
	if err != nil {
		return nil, err
	}
	return &Manager{policy: policy}, nil
}

func (s *Manager) CheckVolumeGrant(ctx context.Context, caller *identitypb.Identity, operation resourcepb.VolumeAccess_Operation, ownerUID, poolUID string) error {
	return s.policy.CheckVolumeGrant(ctx, caller, operation, ownerUID, poolUID)
}

func (s *Manager) CheckStoragePoolRead(ctx context.Context, caller *identitypb.Identity) error {
	return s.policy.CheckStoragePoolRead(ctx, caller)
}

func (s *Manager) CanRead(ctx context.Context, target *lifecycle.Target, caller, bound *identitypb.Identity) (bool, error) {
	return s.policy.IdentityCanReadTarget(ctx, target, caller, bound)
}

func (s *Manager) ActionAdmin(ctx context.Context, uid string) bool {
	return s.policy.ActionAdmin(ctx, uid)
}

// CheckCreateGrant checks the caller's authority over the proposed binding.
func (s *Manager) CheckCreateGrant(ctx context.Context, boundUID string, caller *identitypb.Identity) error {
	return s.policy.CheckCreateGrant(ctx, boundUID, caller)
}

// CheckGrant requires the caller to hold operation on the target.
func (s *Manager) CheckGrant(
	ctx context.Context, target *lifecycle.Target, caller *identitypb.Identity, operation resourcepb.EnvironmentAccess_Operation,
) error {
	return s.policy.CheckGrant(ctx, target, caller, operation)
}

func (s *Manager) Eligibility(ctx context.Context, target *lifecycle.Target) (*environmentlifecyclepb.ResumeEligibility, int64, error) {
	return s.policy.Eligibility(ctx, target)
}

// InventoryEligibility evaluates a local service reader without operator authority.
func (s *Manager) InventoryEligibility(ctx context.Context, target *lifecycle.Target, reader lifecycle.ServiceWakeCaller) (*environmentlifecyclepb.ResumeEligibility, int64, error) {
	view, err := s.policy.ReadTarget(ctx, target)
	if err != nil {
		return nil, 0, err
	}
	eligibility, err := s.policy.EligibilityFor(ctx, view, reader, false)
	return eligibility, view.Spec.WakeGeneration, err
}

func (s *Manager) AssessAutomaticWake(ctx context.Context, target *lifecycle.Target, caller lifecycle.WakeCaller) (*environmentlifecyclepb.WakeAssessment, error) {
	return s.policy.AssessAutomaticWake(ctx, target, caller)
}

func (s *Manager) ResumeEnvironment(
	ctx context.Context,
	target *identitypb.EnvironmentTarget, token string,
) (*environmentpb.ResumeEnvironmentResponse, error) {
	if target == nil {
		return nil, status.Error(codes.InvalidArgument, "target is required")
	}

	if !lifecycle.ValidTarget(target) {
		return nil, status.Error(codes.InvalidArgument, "target namespace, name and UID are required")
	}
	caller, operator, err := s.policy.AdmittedResumeCaller(ctx)
	if err != nil {
		return nil, err
	}
	view, err := s.policy.ReadTarget(ctx, target)
	if err != nil {
		return nil, err
	}
	eligibility, err := s.policy.EligibilityFor(ctx, view, caller, operator)
	if err != nil {
		return nil, err
	}
	if eligibility.GetState() != environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_AVAILABLE {
		return nil, s.policy.ResumeDenial(ctx, target, caller, eligibility)
	}
	if token == "" && !operator {
		return nil, status.Error(codes.InvalidArgument, "resume_token is required")
	}
	if token != "" && token != lifecycle.NewResumeToken(target, view.Spec.WakeGeneration) {
		return stateChangedResponse(target, view, eligibility, environmentlifecyclepb.WakeReason_WAKE_REASON_TARGET_CHANGED), nil
	}

	resumeToken := token
	if resumeToken == "" {
		// A direct operator may start a fresh intent without a Discovery token. Capture the
		// observed generation anyway so conflict retries cannot silently advance a later one.
		resumeToken = lifecycle.NewResumeToken(target, view.Spec.WakeGeneration)
	}
	assessment := s.policy.ApplyExplicitResume(ctx, target, caller, resumeToken, operator)
	switch assessment.GetState() {
	case environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED:
		return resumeResponse(target, assessment.GetTargetGeneration(), environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED, eligibility, assessment), nil
	case environmentlifecyclepb.WakeState_WAKE_STATE_NOT_NEEDED:
		return resumeResponse(target, assessment.GetTargetGeneration(), environmentpb.ResumeOutcome_RESUME_OUTCOME_ALREADY_RUNNING, eligibility, assessment), nil
	case environmentlifecyclepb.WakeState_WAKE_STATE_DENIED:
		current, err := s.policy.ReadTarget(ctx, target)
		if err != nil {
			return nil, err
		}
		currentEligibility, err := s.policy.EligibilityFor(ctx, current, caller, operator)
		if err != nil {
			return nil, err
		}
		return nil, s.policy.ResumeDenial(ctx, target, caller, currentEligibility)
	case environmentlifecyclepb.WakeState_WAKE_STATE_NOT_EVALUATED:
		if assessment.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_TARGET_CHANGED {
			return nil, status.Error(codes.Unavailable, "resume state is unavailable")
		}
		current, err := s.policy.ReadTarget(ctx, target)
		if err != nil {
			return nil, err
		}
		currentEligibility, err := s.policy.EligibilityFor(ctx, current, caller, operator)
		if err != nil {
			return nil, err
		}
		return stateChangedResponse(target, current, currentEligibility, assessment.GetReason()), nil
	case environmentlifecyclepb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN:
		return nil, rpcWithAssessment(codes.Unavailable, "resume outcome is unknown", assessment)
	case environmentlifecyclepb.WakeState_WAKE_STATE_FAILED:
		return nil, assessmentRPCError(assessment)
	default:
		return nil, status.Error(codes.Unavailable, "resume state is unavailable")
	}
}

// WakeEnvironment applies the requester's automatic-wake policy for an attempt the admitted wake
// executor already reserved. The caller authorizes the executor; every policy outcome, including
// denial and an unknown patch outcome, is a typed assessment rather than an RPC error.
func (s *Manager) WakeEnvironment(
	ctx context.Context,
	target *identitypb.EnvironmentTarget, requester lifecycle.WakeCaller, generation int64,
) (*environmentpb.WakeEnvironmentResponse, error) {
	wake, err := s.policy.ApplyReservedWake(ctx, target, requester, generation)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return &environmentpb.WakeEnvironmentResponse{Wake: wake}, nil
}

func rpcWithAssessment(code codes.Code, message string, assessment *environmentlifecyclepb.WakeAssessment) error {
	result := status.New(code, message)
	withDetails, err := result.WithDetails(assessment)
	if err != nil {
		return result.Err()
	}
	return withDetails.Err()
}

func assessmentRPCError(assessment *environmentlifecyclepb.WakeAssessment) error {
	code := codes.Unavailable
	message := "Environment state is unavailable"
	if assessment.GetError() != nil {
		code = codes.Code(assessment.GetError().GetCode())
		message = assessment.GetError().GetMessage()
	}
	return rpcWithAssessment(code, message, assessment)
}

func resumeResponse(
	target *lifecycle.Target,
	generation int64,
	outcome environmentpb.ResumeOutcome,
	eligibility *environmentlifecyclepb.ResumeEligibility,
	wake *environmentlifecyclepb.WakeAssessment,
) *environmentpb.ResumeEnvironmentResponse {
	return &environmentpb.ResumeEnvironmentResponse{
		EnvironmentUid: target.GetUid(), Outcome: outcome, WakeGeneration: proto.Int64(generation), Eligibility: eligibility, Wake: wake,
	}
}

func stateChangedResponse(
	target *lifecycle.Target,
	view *environmentapi.Environment,
	eligibility *environmentlifecyclepb.ResumeEligibility,
	reason environmentlifecyclepb.WakeReason,
) *environmentpb.ResumeEnvironmentResponse {
	wake := lifecycle.AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_NOT_EVALUATED, reason, view.Spec.WakeGeneration)
	return resumeResponse(target, view.Spec.WakeGeneration, environmentpb.ResumeOutcome_RESUME_OUTCOME_STATE_CHANGED, eligibility, wake)
}

// CheckResumeCaller gates UID lookup before reading any target record.
func (s *Manager) CheckResumeCaller(ctx context.Context) error {
	_, _, err := s.policy.AdmittedResumeCaller(ctx)
	return err
}
