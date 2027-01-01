package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentreader"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const maxPatchAttempts = 5

var (
	errInvalidTarget = errors.New("exact Environment target is required")
	errInvalidCaller = errors.New("admitted caller identity is incomplete")
)

// Options configure shared lifecycle authorization and guarded writes. WakeServiceCallers are
// automatic-wake brokers; they do not authorize explicit RPC calls or override a requested stop.
// OperatorServiceCallers are a separate explicit-resume grant. EnvironmentRules and PolicyReady
// provide Identity explicit-resume authority; either being absent fails closed for Identity callers.
// Identities resolves the live incarnation of Identities in Namespace: Environment execution principals and
// Identity callers.
type Options struct {
	Namespace string
	// Objects reads the ServiceAccounts of callers.
	Objects client.Client
	// Records reads and writes the Environments.
	Records                Records
	Identities             auth.IdentityUIDReader
	WakeServiceCallers     []string
	OperatorServiceCallers []string
	EnvironmentRules       *reader.Index[access.Rule]
	PolicyReady            func() error
}

// Records reads and writes the Environments, as the Environments record store's Records does.
type Records interface {
	environmentreader.Records
	// WriteSpec applies change to the spec of environment as read and writes it over that record, failing with Conflict
	// when the record changed since.
	WriteSpec(ctx context.Context, environment *environmentapi.Environment, change func(*environmentapi.EnvironmentSpec)) error
}

// Policy holds the permission checks and optimistic Environment writes behind explicit resume and
// WakeEnvironment. It owns neither RPC handling nor wake budgets.
// Objects must be an uncached API client so every authorization and patch uses
// current target, caller and execution-principal facts. Identity grants use the policy reader
// observation and readiness contract.
type Policy struct {
	namespace        string
	objects          client.Client
	identities       auth.IdentityUIDReader
	environments     *environmentreader.Reader
	wakeServices     sets.Set[string]
	operatorServices sets.Set[string]
	environmentRules *reader.Index[access.Rule]
	policyReady      func() error
	records          Records
}

// WithWakeRecords binds a request-local writer to the same Environment store.
func (s Policy) WithWakeRecords(records Records) *Policy { s.records = records; return &s }

// NewPolicy requires an uncached Kubernetes client; policy views remain local to each consumer.
func NewPolicy(options Options) (*Policy, error) {
	if options.Namespace == "" || options.Objects == nil || options.Records == nil || options.Identities == nil {
		return nil, errors.New("Environment namespace, uncached Kubernetes client, Environment records and Identity reader are required")
	}
	if err := auth.ValidateServiceCallers(options.WakeServiceCallers); err != nil {
		return nil, fmt.Errorf("wake service callers: %w", err)
	}
	if err := auth.ValidateServiceCallers(options.OperatorServiceCallers); err != nil {
		return nil, fmt.Errorf("operator service callers: %w", err)
	}
	environments, err := environmentreader.New(options.Namespace, options.Records, options.Identities)
	if err != nil {
		return nil, err
	}
	return &Policy{
		namespace: options.Namespace, objects: options.Objects, identities: options.Identities, environments: environments,
		environmentRules: options.EnvironmentRules, policyReady: options.PolicyReady, records: options.Records,
		wakeServices: sets.New(options.WakeServiceCallers...), operatorServices: sets.New(options.OperatorServiceCallers...),
	}, nil
}

// Eligibility reports the current explicit-resume authority and the generation from the same
// uncached Environment read. Trusted operator eligibility is reported only for direct Pod-bound calls.
func (s *Policy) Eligibility(ctx context.Context, target *Target) (*environmentlifecyclepb.ResumeEligibility, int64, error) {
	caller, operator, err := s.AdmittedResumeCaller(ctx)
	if err != nil {
		return nil, 0, err
	}
	view, err := s.ReadTarget(ctx, target)
	if err != nil {
		return nil, 0, err
	}
	eligibility, err := s.EligibilityFor(ctx, view, caller, operator)
	if err != nil {
		return nil, 0, err
	}
	return eligibility, view.Spec.WakeGeneration, nil
}

// AssessAutomaticWake reports current automatic-wake policy without reserving budget or changing
// Environment state. Discovery uses it to describe whether a suspended target may wake on delivery.
func (s *Policy) AssessAutomaticWake(ctx context.Context, target *Target, caller WakeCaller) (*environmentlifecyclepb.WakeAssessment, error) {
	if !ValidTarget(target) || target.Namespace != s.namespace {
		return assessment(environmentlifecyclepb.WakeState_WAKE_STATE_FAILED, environmentlifecyclepb.WakeReason_WAKE_REASON_TARGET_CHANGED, nil), nil
	}
	if !validWakeCaller(caller) {
		return nil, errInvalidCaller
	}
	view, err := s.ReadTarget(ctx, target)
	if err != nil {
		return assessmentFromError(err), nil
	}
	return s.automaticWakeAssessment(ctx, view, caller), nil
}

func (s *Policy) applyResume(
	ctx context.Context,
	target *Target,
	caller WakeCaller,
	resumeToken string,
	operator bool,
	automatic bool,
) *environmentlifecyclepb.WakeAssessment {
	for attempt := 0; attempt < maxPatchAttempts; attempt++ {
		view, err := s.ReadTarget(ctx, target)
		if err != nil {
			return assessmentFromError(err)
		}
		reason := environmentlifecyclepb.WakeReason_WAKE_REASON_UNSPECIFIED
		if automatic {
			wake := s.automaticWakeAssessment(ctx, view, caller)
			if wake.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_ELIGIBLE {
				return wake
			}
			reason = wake.GetReason()
		} else {
			eligibility, err := s.EligibilityFor(ctx, view, caller, operator)
			if err != nil {
				return failureAssessment(codes.Unavailable, "caller or execution account state is unavailable", environmentlifecyclepb.WakeReason_WAKE_REASON_BACKEND_STATE_UNAVAILABLE, view.Spec.WakeGeneration)
			}
			if eligibility.GetState() != environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_AVAILABLE {
				return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, wakeReasonForEligibility(eligibility), view.Spec.WakeGeneration)
			}
		}
		if resumeToken != "" && resumeToken != NewResumeToken(target, view.Spec.WakeGeneration) {
			return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_NOT_EVALUATED, environmentlifecyclepb.WakeReason_WAKE_REASON_TARGET_CHANGED, view.Spec.WakeGeneration)
		}
		if view.Spec.WakeGeneration == math.MaxInt64 {
			return failureAssessment(codes.FailedPrecondition, "wake generation cannot be incremented", environmentlifecyclepb.WakeReason_WAKE_REASON_BACKEND_STATE_UNAVAILABLE, view.Spec.WakeGeneration)
		}
		if stopping := stoppingAssessment(view); stopping != nil {
			return stopping
		}

		idleSuspended := view.Status.StopStage == observedstate.StopStageStopped && idleSuspensionAtCurrentGeneration(view)
		if !idleSuspended {
			if view.Spec.Running {
				return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_NOT_NEEDED, environmentlifecyclepb.WakeReason_WAKE_REASON_UNSPECIFIED, view.Spec.WakeGeneration)
			}
			if !operator {
				return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, environmentlifecyclepb.WakeReason_WAKE_REASON_OPERATOR_REQUESTED_STOP, view.Spec.WakeGeneration)
			}
		}

		nextGeneration := view.Spec.WakeGeneration + 1
		err = s.records.WriteSpec(ctx, view.DeepCopy(), func(spec *environmentapi.EnvironmentSpec) {
			spec.Running = true
			spec.WakeGeneration = nextGeneration
		})
		if recordstore.IsConflict(err) {
			continue
		}
		if err != nil {
			return unknownAssessment(view.Spec.WakeGeneration)
		}
		return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED, reason, nextGeneration)
	}
	return failureAssessment(codes.Aborted, "Environment changed during all guarded resume attempts", environmentlifecyclepb.WakeReason_WAKE_REASON_TARGET_CHANGED, -1)
}

func (s *Policy) automaticWakeAssessment(ctx context.Context, view *environmentapi.Environment, caller WakeCaller) *environmentlifecyclepb.WakeAssessment {
	generation := view.Spec.WakeGeneration
	if stopping := stoppingAssessment(view); stopping != nil {
		return stopping
	}
	if view.StopRequested() {
		return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, environmentlifecyclepb.WakeReason_WAKE_REASON_OPERATOR_REQUESTED_STOP, generation)
	}
	if !view.Spec.WakeOnSend {
		return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_AUTOMATIC_WAKE_DISABLED, environmentlifecyclepb.WakeReason_WAKE_REASON_RESUME_POLICY_DISABLED, generation)
	}
	switch caller := caller.(type) {
	case AccountWakeCaller:
		return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED, generation)
	case IdentityWakeCaller:
		return s.identityWakeAssessment(ctx, view, caller.Identity)
	case ServiceWakeCaller:
		if !s.wakeServices.Has(caller.SPIFFEID) {
			return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED, generation)
		}
		return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_ELIGIBLE, environmentlifecyclepb.WakeReason_WAKE_REASON_ALLOWED_WAKE_BROKER, generation)
	default:
		panic(fmt.Sprintf("unknown wake caller %T", caller))
	}
}

func stoppingAssessment(view *environmentapi.Environment) *environmentlifecyclepb.WakeAssessment {
	generation := view.Spec.WakeGeneration
	if view.Status.StopStage == observedstate.StopStageDeleting || view.DeletionTimestamp != nil {
		return failureAssessment(codes.NotFound, "Environment is deleting", environmentlifecyclepb.WakeReason_WAKE_REASON_DELETING, generation)
	}
	if view.Status.StopStage == observedstate.StopStageQuiescing {
		return failureAssessment(codes.FailedPrecondition, "Environment is quiescing", environmentlifecyclepb.WakeReason_WAKE_REASON_QUIESCING, generation)
	}
	if idleSuspensionAtCurrentGeneration(view) && view.Status.StopStage != observedstate.StopStageStopped {
		return failureAssessment(codes.FailedPrecondition, "Environment has not completed its idle suspension", environmentlifecyclepb.WakeReason_WAKE_REASON_QUIESCING, generation)
	}
	return nil
}

func idleSuspensionAtCurrentGeneration(view *environmentapi.Environment) bool {
	return view.Spec.Running && view.Status.OperatingMode == environmentapi.OperatingModeSuspended &&
		view.IdleAtCurrentGeneration()
}

// identityWakeAssessment authorizes the Environment's currently bound Identity under the existing
// resume-policy opt-in. It never resolves or falls back to the Environment's same-name ServiceAccount.
func (s *Policy) identityWakeAssessment(ctx context.Context, view *environmentapi.Environment, caller *identitypb.Identity) *environmentlifecyclepb.WakeAssessment {
	generation := view.Spec.WakeGeneration
	named, found, err := s.environments.ExecutionIdentity(ctx, &environmentreader.Identity{
		Namespace: view.Namespace, Name: view.Name, Uid: string(view.UID),
	})
	if err != nil {
		return failureAssessment(codes.Unavailable, "execution Identity state is unavailable", environmentlifecyclepb.WakeReason_WAKE_REASON_BACKEND_STATE_UNAVAILABLE, generation)
	}
	switch {
	case !found || named == nil:
		// The Environment acts as no live Identity: the caller is not its execution principal.
		return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED, generation)
	case named.GetUid() != caller.GetUid():
		return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED, generation)
	case view.Spec.ResumePolicy == nil || !view.Spec.ResumePolicy.AllowOwnServiceAccount:
		return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, environmentlifecyclepb.WakeReason_WAKE_REASON_RESUME_POLICY_DISABLED, generation)
	}
	return AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_ELIGIBLE, environmentlifecyclepb.WakeReason_WAKE_REASON_UNSPECIFIED, generation)
}

// EligibilityFor evaluates explicit authority against this current Environment view and live principals.
func (s *Policy) EligibilityFor(ctx context.Context, view *environmentapi.Environment, caller WakeCaller, operator bool) (*environmentlifecyclepb.ResumeEligibility, error) {
	switch caller := caller.(type) {
	case AccountWakeCaller:
		live, err := s.callerAccountCurrent(ctx, caller.Account)
		if err != nil {
			return nil, rpcerror.Fail(ctx, codes.Unavailable, "caller ServiceAccount state is unavailable", err)
		}
		if !live {
			return denied(environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_EXECUTION_ACCOUNT_CHANGED), nil
		}
		if view.StopRequested() {
			return denied(environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_OPERATOR_REQUESTED_STOP), nil
		}
		return denied(environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_CALLER_NOT_EXECUTION_ACCOUNT), nil
	case IdentityWakeCaller:
		if operator && s.ActionAdmin(ctx, caller.Identity.GetUid()) {
			return allowed(environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_ALLOWED_TRUSTED_OPERATOR), nil
		}
		return s.identityEligibility(ctx, view, caller.Identity)
	case ServiceWakeCaller:
		if operator {
			return allowed(environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_ALLOWED_TRUSTED_OPERATOR), nil
		}
		return denied(environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_CALLER_NOT_EXECUTION_ACCOUNT), nil
	default:
		return nil, errInvalidCaller
	}
}

func (s *Policy) identityEligibility(ctx context.Context, view *environmentapi.Environment, caller *identitypb.Identity) (*environmentlifecyclepb.ResumeEligibility, error) {
	if !validIdentity(caller) {
		return nil, status.Error(codes.Unauthenticated, errInvalidCaller.Error())
	}
	live, err := s.callerIdentityCurrent(ctx, caller)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "caller Identity state is unavailable", err)
	}
	if !live {
		return denied(environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_EXECUTION_ACCOUNT_CHANGED), nil
	}
	granted, err := s.identityHolds(ctx, view, caller, resourcepb.EnvironmentAccess_OPERATION_RESUME)
	if err != nil {
		return nil, err
	}
	if view.StopRequested() {
		if !granted {
			return denied(environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_CALLER_NOT_EXECUTION_ACCOUNT), nil
		}
		return denied(environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_OPERATOR_REQUESTED_STOP), nil
	}
	if granted {
		return allowed(environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_ALLOWED_IDENTITY_GRANT), nil
	}
	return denied(environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_CALLER_NOT_EXECUTION_ACCOUNT), nil
}

// identityHolds reports whether the caller's grants give operation on the Environment as it is now. A grant through
// the Environment's bound Identity holds only while that binding is live.
func (s *Policy) identityHolds(
	ctx context.Context, view *environmentapi.Environment, caller *identitypb.Identity, operation resourcepb.EnvironmentAccess_Operation,
) (bool, error) {
	if s.environmentRules == nil || s.policyReady == nil {
		return false, status.Error(codes.Unavailable, "environment policy is unavailable")
	}
	if err := s.policyReady(); err != nil {
		return false, rpcerror.Fail(ctx, codes.Unavailable, "environment policy is unavailable", err)
	}
	environment := access.Environment{Name: view.Name, UID: view.UID}
	if view.Spec.Identity != nil {
		environment.Identity = &reader.Identity{UID: view.Spec.Identity.UID}
	}
	grant := access.Evaluate(s.environmentRules, reader.Identity{UID: caller.GetUid()}, operation, environment)
	if grant != access.GrantedViaBoundIdentity {
		return grant == access.Granted, nil
	}
	bound, found, err := s.environments.ExecutionIdentity(ctx, &environmentreader.Identity{
		Namespace: view.Namespace, Name: view.Name, Uid: string(view.UID),
	})
	if err != nil {
		return false, rpcerror.Fail(ctx, codes.Unavailable, "target Identity state is unavailable", err)
	}
	return found && bound != nil && view.Spec.Identity.Matches(bound.GetUid()), nil
}

// ActionAdmin reports a fresh Environments admin grant for the Action caller.
// Its receiver selects the methods that accept the grant.
func (s *Policy) ActionAdmin(ctx context.Context, uid string) bool {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return false
	}
	caller, ok := admitted.(auth.DelegatedServiceIdentityAdmission)
	return ok && caller.Actor.SPIFFEID == peertls.ActionsURI && caller.Provenance.GetAction() != nil &&
		caller.EffectiveCaller.UID == uid && s.policyReady != nil && s.policyReady() == nil &&
		access.IsAdmin(s.environmentRules, reader.Identity{UID: uid})
}

// CheckCreateGrant authorizes a proposed binding without looking up an Environment.
func (s *Policy) CheckCreateGrant(ctx context.Context, boundUID string, caller *identitypb.Identity) error {
	if !validIdentity(caller) {
		return status.Error(codes.Unauthenticated, errInvalidCaller.Error())
	}
	if s.environmentRules == nil || s.policyReady == nil {
		return status.Error(codes.Unavailable, "environment policy is unavailable")
	}
	if err := s.policyReady(); err != nil {
		return rpcerror.Fail(ctx, codes.Unavailable, "environment policy is unavailable", err)
	}
	live, err := s.callerIdentityCurrent(ctx, caller)
	if err != nil {
		return rpcerror.Fail(ctx, codes.Unavailable, "caller Identity state is unavailable", err)
	}
	if live && access.CanCreate(s.environmentRules, reader.Identity{UID: caller.GetUid()}, boundUID) {
		return nil
	}
	return status.Error(codes.PermissionDenied, "this call requires an Environment create grant for the caller's Identity")
}

// CheckGrant requires the caller's current Identity to hold operation on the target. A caller that cannot read the
// target finds it missing.
func (s *Policy) CheckGrant(
	ctx context.Context, target *Target, caller *identitypb.Identity, operation resourcepb.EnvironmentAccess_Operation,
) error {
	if !validIdentity(caller) {
		return status.Error(codes.Unauthenticated, errInvalidCaller.Error())
	}
	view, err := s.ReadTarget(ctx, target)
	if err != nil {
		return err
	}
	live, err := s.callerIdentityCurrent(ctx, caller)
	if err != nil {
		return rpcerror.Fail(ctx, codes.Unavailable, "caller Identity state is unavailable", err)
	}
	if live {
		if s.ActionAdmin(ctx, caller.GetUid()) {
			return nil
		}
		granted, err := s.identityHolds(ctx, view, caller, operation)
		if err != nil || granted {
			return err
		}
	}
	readable, err := s.identityCanReadTarget(ctx, target, caller)
	if err != nil {
		return err
	}
	if !readable {
		return status.Error(codes.NotFound, "Environment target not found")
	}
	return status.Errorf(codes.PermissionDenied, "this call requires an Environment grant of %v", operation)
}

func (s *Policy) explicitOperator(ctx context.Context, caller WakeCaller) bool {
	service, ok := caller.(ServiceWakeCaller)
	if !ok {
		return false
	}
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return false
	}
	admitted, ok := admission.(auth.ServiceAdmission)
	return ok && admitted.Caller.SPIFFEID == service.SPIFFEID && s.operatorServices.Has(service.SPIFFEID)
}

// AdmittedResumeCaller preserves the effective Identity and a service operator's provenance.
func (s *Policy) AdmittedResumeCaller(ctx context.Context) (WakeCaller, bool, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, false, status.Error(codes.Unauthenticated, errInvalidCaller.Error())
	}
	switch caller := admission.(type) {
	case auth.DirectAdmission:
		if !validServiceAccount(caller.Caller) {
			return nil, false, status.Error(codes.Unauthenticated, errInvalidCaller.Error())
		}
		return AccountWakeCaller{Account: caller.Caller}, false, nil
	case auth.ServiceAdmission:
		if err := auth.ValidateServiceCallers([]string{caller.Caller.SPIFFEID}); err != nil {
			return nil, false, status.Error(codes.Unauthenticated, errInvalidCaller.Error())
		}
		wakeCaller := ServiceWakeCaller{SPIFFEID: caller.Caller.SPIFFEID}
		return wakeCaller, s.explicitOperator(ctx, wakeCaller), nil
	case auth.IdentityAdmission:
		identity := &identitypb.Identity{Uid: caller.Caller.Identity.UID}
		if !validIdentity(identity) {
			return nil, false, status.Error(codes.Unauthenticated, errInvalidCaller.Error())
		}
		return IdentityWakeCaller{Identity: identity}, false, nil
	case auth.DelegatedServiceIdentityAdmission:
		identity := &identitypb.Identity{Uid: caller.EffectiveCaller.UID}
		if !validIdentity(identity) {
			return nil, false, status.Error(codes.Unauthenticated, errInvalidCaller.Error())
		}
		return IdentityWakeCaller{Identity: identity}, s.ActionAdmin(ctx, identity.GetUid()), nil
	default:
		return nil, false, status.Error(codes.Unauthenticated, errInvalidCaller.Error())
	}
}

func (s *Policy) callerAccountCurrent(ctx context.Context, caller *ServiceAccountIdentity) (bool, error) {
	if !validServiceAccount(caller) {
		return false, nil
	}
	var account corev1.ServiceAccount
	if err := s.objects.Get(ctx, types.NamespacedName{Namespace: caller.GetAccount().GetNamespace(), Name: caller.GetAccount().GetName()}, &account); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return account.UID != "" && string(account.UID) == caller.GetUid() && account.DeletionTimestamp == nil, nil
}

func (s *Policy) callerIdentityCurrent(ctx context.Context, caller *identitypb.Identity) (bool, error) {
	if !validIdentity(caller) {
		return false, nil
	}
	// Resolve by UID alone: the UID names the incarnation.
	_, found, err := s.identities.GetIdentityName(ctx, caller.GetUid())
	if err != nil {
		return false, err
	}
	return found, nil
}

// ResumeDenial hides a foreign target when the denied Identity cannot read it.
func (s *Policy) ResumeDenial(ctx context.Context, target *Target, caller WakeCaller, eligibility *environmentlifecyclepb.ResumeEligibility) error {
	identityCaller, isIdentity := caller.(IdentityWakeCaller)
	if isIdentity {
		readable, err := s.identityCanReadTarget(ctx, target, identityCaller.Identity)
		if err != nil {
			return err
		}
		if !readable {
			return status.Error(codes.NotFound, "Environment target not found")
		}
	}
	return permissionDenied(eligibility)
}

func (s *Policy) identityCanReadTarget(ctx context.Context, target *Target, caller *identitypb.Identity) (bool, error) {
	bound, found, err := s.environments.ExecutionIdentity(ctx, &environmentreader.Identity{
		Namespace: target.Namespace, Name: target.Name, Uid: target.Uid,
	})
	if err != nil {
		return false, rpcerror.Fail(ctx, codes.Unavailable, "target Identity state is unavailable", err)
	}
	if !found {
		return false, nil
	}
	return s.IdentityCanReadTarget(ctx, target, caller, bound)
}

// CheckVolumeGrant requires a live caller with a grant for the operation and exact pool.
func (s *Policy) CheckVolumeGrant(ctx context.Context, caller *identitypb.Identity, operation resourcepb.VolumeAccess_Operation, ownerUID, poolUID string) error {
	if s.environmentRules == nil || s.policyReady == nil || s.policyReady() != nil {
		return status.Error(codes.Unavailable, "Volume policy unavailable")
	}
	live, err := s.callerIdentityCurrent(ctx, caller)
	if err != nil {
		return status.Error(codes.Unavailable, "Volume caller unavailable")
	}
	if !live || !access.AllowsVolume(s.environmentRules, reader.Identity{UID: caller.GetUid()}, operation, ownerUID, poolUID) {
		return status.Error(codes.PermissionDenied, "Volume operation requires ownership and a grant for this pool")
	}
	return nil
}

// CheckStoragePoolRead requires a current Identity and a live policy grant.
func (s *Policy) CheckStoragePoolRead(ctx context.Context, caller *identitypb.Identity) error {
	if s.environmentRules == nil || s.policyReady == nil || s.policyReady() != nil {
		return status.Error(codes.Unavailable, "storage pool policy unavailable")
	}
	live, err := s.callerIdentityCurrent(ctx, caller)
	if err != nil {
		return status.Error(codes.Unavailable, "storage pool caller unavailable")
	}
	if live {
		for _, grant := range s.environmentRules.Grants(reader.Identity{UID: caller.Uid}) {
			for _, set := range grant.Sets {
				for _, rule := range set.Rules {
					if rule.Rule.StoragePoolRead {
						return nil
					}
				}
			}
		}
	}
	return status.Error(codes.PermissionDenied, "storage pool read access required")
}

// IdentityCanReadTarget checks discovery against the live binding of this exact target.
func (s *Policy) IdentityCanReadTarget(ctx context.Context, target *Target, caller, bound *identitypb.Identity) (bool, error) {
	if !validIdentity(caller) {
		return false, nil
	}
	if bound != nil && bound.GetUid() == caller.GetUid() {
		return true, nil
	}
	if s.environmentRules == nil || s.policyReady == nil || s.policyReady() != nil {
		return false, nil
	}
	live, err := s.callerIdentityCurrent(ctx, caller)
	if err != nil || !live {
		return false, err
	}
	env := access.Environment{Name: target.Name, UID: types.UID(target.Uid)}
	if bound != nil {
		env.Identity = &reader.Identity{UID: bound.GetUid()}
	}
	return access.Evaluate(s.environmentRules, reader.Identity{UID: caller.Uid}, resourcepb.EnvironmentAccess_OPERATION_READ, env) != access.Denied, nil
}

// ReadTarget reads one exact live UID from the configured namespace without a cache.
func (s *Policy) ReadTarget(ctx context.Context, target *Target) (*environmentapi.Environment, error) {
	if !ValidTarget(target) || target.Namespace != s.namespace {
		return nil, status.Error(codes.NotFound, "Environment target not found")
	}
	object, err := s.records.Get(ctx, types.NamespacedName{Namespace: target.Namespace, Name: target.Name})
	if errors.Is(err, recordstore.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "Environment target not found")
	} else if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Environment state is unavailable", err)
	}
	if string(object.UID) != target.Uid || object.DeletionTimestamp != nil {
		return nil, status.Error(codes.NotFound, "Environment target not found")
	}
	return object, nil
}

// ValidTarget requires namespace, name and UID, so name reuse cannot retarget a request.
func ValidTarget(target *Target) bool {
	return target != nil && target.Namespace != "" && target.Name != "" && target.Uid != ""
}

func validServiceAccount(account *ServiceAccountIdentity) bool {
	return account != nil && account.GetAccount() != nil && account.GetAccount().GetNamespace() != "" && account.GetAccount().GetName() != "" && account.GetUid() != ""
}

func validIdentity(identity *identitypb.Identity) bool {
	return identity != nil && identity.GetUid() != ""
}

func validWakeCaller(caller WakeCaller) bool {
	switch caller := caller.(type) {
	case AccountWakeCaller:
		return validServiceAccount(caller.Account)
	case IdentityWakeCaller:
		return caller.Identity.GetUid() != ""
	case ServiceWakeCaller:
		return auth.ValidateServiceCallers([]string{caller.SPIFFEID}) == nil
	default:
		return false
	}
}

func allowed(reason environmentlifecyclepb.ResumeEligibilityReason) *environmentlifecyclepb.ResumeEligibility {
	return &environmentlifecyclepb.ResumeEligibility{State: environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_AVAILABLE, Reason: reason}
}

func denied(reason environmentlifecyclepb.ResumeEligibilityReason) *environmentlifecyclepb.ResumeEligibility {
	return &environmentlifecyclepb.ResumeEligibility{State: environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_DENIED, Reason: reason}
}

func wakeReasonForEligibility(eligibility *environmentlifecyclepb.ResumeEligibility) environmentlifecyclepb.WakeReason {
	switch eligibility.GetReason() {
	case environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_OPERATOR_REQUESTED_STOP:
		return environmentlifecyclepb.WakeReason_WAKE_REASON_OPERATOR_REQUESTED_STOP
	case environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_EXECUTION_ACCOUNT_CHANGED:
		return environmentlifecyclepb.WakeReason_WAKE_REASON_EXECUTION_ACCOUNT_CHANGED
	case environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_POLICY_DISABLED:
		return environmentlifecyclepb.WakeReason_WAKE_REASON_RESUME_POLICY_DISABLED
	default:
		return environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED
	}
}

func assessment(state environmentlifecyclepb.WakeState, reason environmentlifecyclepb.WakeReason, generation *int64) *environmentlifecyclepb.WakeAssessment {
	result := &environmentlifecyclepb.WakeAssessment{State: state, Reason: reason, ObservedAt: timestamppb.New(time.Now().UTC())}
	if generation != nil && *generation >= 0 {
		result.TargetGeneration = proto.Int64(*generation)
	}
	return result
}

// AssessmentFor records a typed lifecycle outcome with its observed generation and timestamp.
func AssessmentFor(state environmentlifecyclepb.WakeState, reason environmentlifecyclepb.WakeReason, generation int64) *environmentlifecyclepb.WakeAssessment {
	return assessment(state, reason, &generation)
}

func assessmentFromError(err error) *environmentlifecyclepb.WakeAssessment {
	if status.Code(err) == codes.NotFound {
		return assessment(environmentlifecyclepb.WakeState_WAKE_STATE_FAILED, environmentlifecyclepb.WakeReason_WAKE_REASON_TARGET_CHANGED, nil)
	}
	return failureAssessment(codes.Unavailable, "Environment state is unavailable", environmentlifecyclepb.WakeReason_WAKE_REASON_BACKEND_STATE_UNAVAILABLE, -1)
}

func failureAssessment(code codes.Code, message string, reason environmentlifecyclepb.WakeReason, generation int64) *environmentlifecyclepb.WakeAssessment {
	result := AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_FAILED, reason, generation)
	result.Error = status.New(code, message).Proto()
	return result
}

func unknownAssessment(generation int64) *environmentlifecyclepb.WakeAssessment {
	result := AssessmentFor(environmentlifecyclepb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN, environmentlifecyclepb.WakeReason_WAKE_REASON_OUTCOME_UNKNOWN, generation)
	result.Error = status.Convert(status.Error(codes.Unavailable, "guarded Environment patch outcome is unknown")).Proto()
	return result
}

func permissionDenied(eligibility *environmentlifecyclepb.ResumeEligibility) error {
	result := status.New(codes.PermissionDenied, "caller is not authorized to resume this Environment")
	withDetails, err := result.WithDetails(eligibility)
	if err != nil {
		return result.Err()
	}
	return withDetails.Err()
}

// ApplyExplicitResume reauthorizes an admitted caller on every guarded write attempt. The caller
// must capture the token before this operation, including tokenless operator requests.
func (s *Policy) ApplyExplicitResume(ctx context.Context, target *Target, caller WakeCaller, token string, operator bool) *environmentlifecyclepb.WakeAssessment {
	return s.applyResume(ctx, target, caller, token, operator, false)
}

// ApplyReservedWake applies automatic policy for a wake executor that already reserved its budget
// for expectedGeneration+1. It writes only while the wake generation still equals
// expectedGeneration, so the reserved attempt is the only one this call can spend; a later
// generation returns NOT_EVALUATED with TARGET_CHANGED. Unknown patch outcomes are not replayed.
func (s *Policy) ApplyReservedWake(ctx context.Context, target *Target, caller WakeCaller, expectedGeneration int64) (*environmentlifecyclepb.WakeAssessment, error) {
	if !ValidTarget(target) {
		return nil, errInvalidTarget
	}
	if !validWakeCaller(caller) {
		return nil, errInvalidCaller
	}
	if expectedGeneration < 0 {
		return nil, errors.New("expected wake generation must not be negative")
	}
	if target.Namespace != s.namespace {
		return assessment(environmentlifecyclepb.WakeState_WAKE_STATE_FAILED, environmentlifecyclepb.WakeReason_WAKE_REASON_TARGET_CHANGED, nil), nil
	}
	return s.applyResume(ctx, target, caller, NewResumeToken(target, expectedGeneration), false, true), nil
}
