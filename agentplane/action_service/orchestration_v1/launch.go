package orchestrationv1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"k8s.io/apimachinery/pkg/types"
)

// Launched is the result of launch_sandbox.
type Launched struct {
	Environment contract.EnvironmentRef `json:"sandbox"`
	// LauncherGrants are what its launcher may do to it without asking again.
	LauncherGrants []string `json:"launcher_grants"`
}

// launch creates the Environment through its owning service, then writes Action-owned launcher grants.
// The authorized Action broker supplies caller and grant intent so same-name retries cannot adopt
// another launch, including one that requested a different set of grants.
func (e *Executor) launch(ctx context.Context, caller store.Caller, args contract.LaunchArgs) (Launched, error) {
	for _, list := range [][]string{args.PolicySets, args.InboxTags, args.LauncherGrants} {
		slices.Sort(list)
	}
	origin, launcher, err := e.launchCaller(ctx, caller)
	if err != nil {
		return Launched{}, err
	}
	// Refuse before creating the execution Identity or Sandbox. A historical
	// ServiceAccount caller can be attributed but cannot receive a new grant.
	launcherIdentity := origin.GetCallerIdentity()
	if len(args.LauncherGrants) != 0 && launcherIdentity == nil {
		return Launched{}, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ENVIRONMENT_REFUSED, "launcher grants require an Identity caller")
	}
	// EnvironmentService resolves the label from the UID or its receipt. Keep
	// the verified pair locally for the PolicyService grant and stable launch keys.
	if launcherIdentity != nil {
		origin.CallerIdentity = &identitypb.Identity{Uid: launcherIdentity.Uid}
	}
	origin.ActionGroup, origin.LauncherGrants = e.group, args.LauncherGrants
	// A launch is three operations: the Identity the Sandbox acts as, its PolicySets bound to that
	// Identity, then the Sandbox naming it. No environment operation creates an Identity.
	identity, err := e.launchIdentity(ctx, launcher, args)
	if err != nil {
		return Launched{}, err
	}
	request := &environmentpb.CreateEnvironmentRequest{
		Name: args.Name, Template: args.Template, InboxTags: args.InboxTags,
		ActingIdentityUid:  identity.GetIdentity().GetUid(),
		WakeOnSend:         args.WakeOnSend,
		LaunchOrigin:       origin,
		WorkspaceVolumeUid: args.WorkspaceVolumeUID,
		HarnessStoreUid:    args.HarnessStoreUID,
	}
	if args.IdleSuspendAfterSeconds != nil {
		request.IdleSuspendAfter = durationpb.New(time.Duration(*args.IdleSuspendAfterSeconds) * time.Second)
	}
	target, err := e.environment.CreateEnvironment(ctx, request)
	if err != nil {
		failure := launchError(err)
		var refused *serviceexec.Refusal
		if errors.As(failure, &refused) {
			// Roll back this launch's Identity after a definite refusal. Its key is this launch's, so it is this
			// attempt's or an earlier attempt's of the same launch, never another launch's.
			e.deleteLaunchIdentity(ctx, identity.GetIdentity())
		}
		return Launched{}, failure
	}
	if target.GetName() != args.Name || target.GetUid() == "" {
		return Launched{}, fmt.Errorf("%w: EnvironmentService returned an invalid created target", worker.ErrOutcomeUnknown)
	}
	read, err := e.environment.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()})
	created := read.GetEnvironment()
	switch {
	case status.Code(err) == codes.NotFound || err == nil && (deleting(created) || created.GetUid() != target.GetUid() || created.GetName() != target.GetName()):
		return Launched{}, fmt.Errorf("%w: created Environment was replaced or deleted before launcher grants", worker.ErrOutcomeUnknown)
	case err != nil:
		return Launched{}, fmt.Errorf("%w: reading created Environment: %w", worker.ErrOutcomeUnknown, err)
	}
	if err := e.grant(ctx, launcherIdentity, target, identity.GetIdentity().GetUid(), args.LauncherGrants); err != nil {
		var refused *serviceexec.Refusal
		if errors.As(err, &refused) {
			refused.Message = fmt.Sprintf("Sandbox %q was launched, but its launcher grants were not written: %s", target.GetName(), refused.Message)
		}
		return Launched{}, err
	}
	return Launched{Environment: contract.EnvironmentRef{Name: target.GetName(), UID: types.UID(target.GetUid())}, LauncherGrants: append([]string{}, args.LauncherGrants...)}, nil
}

// deleting is whether environment is in a deletion phase. A suspend's quiescing stage also reads as QUIESCING, so an
// adopting launch that meets one ends with its outcome unknown, and a retry after the suspend completes it.
func deleting(environment *environmentpb.EnvironmentDescriptor) bool {
	switch environment.GetObservedState().GetPhase() {
	case environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_QUIESCING, environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_TEARING_DOWN:
		return true
	}
	return false
}

// launchCaller preserves the authenticated effective caller separately from the Action Service actor.
func (e *Executor) launchCaller(ctx context.Context, caller store.Caller) (*environmentpb.EnvironmentLaunchOrigin, string, error) {
	switch caller := caller.(type) {
	case store.ServiceAccountCaller:
		if caller.Account.Namespace != "" && caller.Account.Name != "" {
			return &environmentpb.EnvironmentLaunchOrigin{Caller: &identitypb.ServiceAccount{Namespace: caller.Account.Namespace, Name: caller.Account.Name}}, "serviceaccount:" + caller.Account.Namespace + "/" + caller.Account.Name, nil
		}
	case store.IdentityCaller:
		if caller.Identity.Name == "" || caller.Identity.UID == "" {
			return nil, "", serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ENVIRONMENT_REFUSED, "launch caller is unknown or its Identity was replaced")
		}
		// GetIdentity reads the API server, so a launcher deleted or replaced since admission is refused here.
		// Resolve by UID: the name only confirms the incarnation the UID names.
		response, err := e.policy.GetIdentity(ctx, &policypb.GetIdentityRequest{Uid: caller.Identity.UID})
		if err != nil && status.Code(err) != codes.NotFound {
			return nil, "", policyError("reading launcher Identity", err, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED)
		}
		if identity := response.GetIdentity(); err == nil &&
			identity.GetIdentity().GetName() == caller.Identity.Name && identity.GetIdentity().GetUid() == caller.Identity.UID && identity.GetDeletionTimestamp() == nil {
			return &environmentpb.EnvironmentLaunchOrigin{CallerIdentity: &identitypb.Identity{Name: caller.Identity.Name, Uid: caller.Identity.UID}}, "identity:" + caller.Identity.Name + "/" + caller.Identity.UID, nil
		}
	}
	return nil, "", serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ENVIRONMENT_REFUSED, "launch caller is unknown or its Identity was replaced")
}

// launchKeys are the PolicyService idempotency keys of a launch's Identity and of its grant: digests of the launcher,
// the Sandbox name and the sorted PolicySets. A retry of the same launch meets the Identity and grant it created,
// while another caller's launch, another launch of the name or a foreign Identity of the name is refused.
func launchKeys(launcher, name string, sets []string) (identity, grant string, err error) {
	intent, err := json.Marshal([]any{launcher, name, sets})
	if err != nil {
		return "", "", err
	}
	digest := sha256.Sum256(intent)
	return "launch-identity-" + hex.EncodeToString(digest[:]), "launch-grant-" + hex.EncodeToString(digest[:]), nil
}

// launchIdentity creates, or on a retry adopts, the Identity a launched Sandbox acts as, named after
// it, and binds the request's PolicySets to it in one binding the Identity owns, both through PolicyService.
func (e *Executor) launchIdentity(ctx context.Context, launcher string, args contract.LaunchArgs) (*policypb.Identity, error) {
	sets := slices.Compact(slices.Sorted(slices.Values(args.PolicySets)))
	if err := e.requireBindablePolicySets(ctx, sets); err != nil {
		return nil, err
	}
	identityKey, grantKey, err := launchKeys(launcher, args.Name, sets)
	if err != nil {
		return nil, err
	}
	created, err := e.policy.CreateIdentity(ctx, &policypb.CreateIdentityRequest{
		Name: args.Name, IdempotencyKey: identityKey,
		Description: fmt.Sprintf("Agent of Sandbox %s, launched by %s through %s.", args.Name, launcher, e.group),
	})
	if status.Code(err) == codes.AlreadyExists {
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_EXISTS, "Identity %s exists and is not this launch's", args.Name)
	}
	if err != nil {
		return nil, policyError("creating Identity "+args.Name, err, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED)
	}
	identity := created.GetIdentity()
	if len(sets) == 0 {
		return identity, nil
	}
	if _, err := e.policy.GrantIdentityPolicyBinding(ctx, &policypb.GrantIdentityPolicyBindingRequest{
		IdentityUid: identity.GetIdentity().GetUid(), PolicySets: sets, IdempotencyKey: grantKey,
	}); err != nil {
		return nil, policyError("granting Identity "+args.Name+" its PolicySets", err, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_LAUNCHER_GRANT_EXISTS)
	}
	return identity, nil
}

// requireBindablePolicySets refuses a launch naming a PolicySet that does not exist, or another
// Sandbox's launcher grant: bound to the new Identity, it would give it the first launcher's grant.
func (e *Executor) requireBindablePolicySets(ctx context.Context, names []string) error {
	namesResponse, err := e.policy.ListPolicySetNames(ctx, &policypb.ListPolicySetNamesRequest{})
	if err != nil {
		return policyError("listing PolicySets", err, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED)
	}
	var missing, launcher []string
	for _, name := range names {
		if !slices.Contains(namesResponse.GetNames(), name) {
			missing = append(missing, name)
		} else if strings.HasSuffix(name, ".launcher") || slices.Contains(namesResponse.GetLauncherNames(), name) {
			launcher = append(launcher, name)
		}
	}
	if len(missing) > 0 {
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_POLICY_SET, "unknown PolicySets: %s", strings.Join(missing, ", "))
	}
	if len(launcher) > 0 {
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_LAUNCHER_POLICY_SET, "PolicySets %s are other Sandboxes' launcher grants", strings.Join(launcher, ", "))
	}
	return nil
}

// deleteLaunchIdentity deletes exactly this launch's Identity incarnation through PolicyService, and by garbage
// collection its binding, after the Sandbox was refused. A failure only leaves an unreferenced Identity behind.
func (e *Executor) deleteLaunchIdentity(ctx context.Context, identity *policypb.PolicyResourceIdentity) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.cleanupBudget)
	defer cancel()
	// Another attempt at this launch can adopt this Identity and win creation before this refusal.
	named, err := e.anyEnvironment(cleanup, func(environment *environmentpb.EnvironmentDescriptor) bool {
		return environment.GetIdentityName() == identity.GetName()
	})
	if err != nil {
		slog.WarnContext(ctx, "orchestration_v1 could not check a refused launch's Identity references", "identity", identity.GetName(), "error", err)
		return
	}
	if named {
		return
	}
	if _, err := e.policy.DeleteIdentity(cleanup, &policypb.DeleteIdentityRequest{
		Namespace: identity.GetNamespace(), Name: identity.GetName(), Uid: identity.GetUid(),
	}); err != nil && status.Code(err) != codes.NotFound {
		slog.WarnContext(ctx, "orchestration_v1 could not delete a refused launch's Identity", "identity", identity.GetName(), "error", err)
	}
}

func launchError(err error) error {
	result := status.Convert(err)
	if result.Code() == codes.AlreadyExists {
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SANDBOX_EXISTS, "%s", result.Message())
	}
	if result.Code() == codes.InvalidArgument {
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "%s", result.Message())
	}
	return environmentError("EnvironmentService create", err)
}

// The Sandbox owns both records. The caller UID also pins the binding to the
// launcher incarnation so deleting the Identity revokes its grant.
func (e *Executor) grant(ctx context.Context, caller *identitypb.Identity, target *environmentpb.CreateEnvironmentResponse, executionUID string, grants []string) error {
	if len(grants) == 0 {
		return nil
	}
	request := &policypb.PutSandboxLauncherGrantRequest{
		EnvironmentUid: target.GetUid(), Grants: grants, ExecutionIdentityUid: executionUID,
		IdentityUid: caller.GetUid(),
	}
	if _, err := e.policy.PutSandboxLauncherGrant(ctx, request); err != nil {
		return policyError("writing launcher grants for "+target.GetName(), err, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_LAUNCHER_GRANT_EXISTS)
	}
	return nil
}

// policyError is err from PolicyService as the attempt's outcome. A refusal PolicyService answers before any effect is
// one of kind; any other failure, Unavailable and Aborted among them, leaves the attempt's outcome unknown.
func policyError(doing string, err error, kind action_servicepb.ExecutionErrorKind) error {
	result := status.Convert(err)
	switch result.Code() {
	case codes.InvalidArgument, codes.NotFound, codes.AlreadyExists, codes.FailedPrecondition, codes.PermissionDenied, codes.Unauthenticated:
		return serviceexec.Refuse(kind, "%s: %s", doing, result.Message())
	}
	return fmt.Errorf("%w: %s: %w", worker.ErrOutcomeUnknown, doing, err)
}

// environmentPage is how many Environments one ListEnvironments call asks for, the most EnvironmentService answers.
const environmentPage = 100

// anyEnvironment reports whether any Environment EnvironmentService lists matches, reading page after page until one
// does or none is left.
func (e *Executor) anyEnvironment(ctx context.Context, match func(*environmentpb.EnvironmentDescriptor) bool) (bool, error) {
	request := &environmentpb.ListEnvironmentsRequest{Limit: environmentPage}
	for {
		page, err := e.environment.ListEnvironments(ctx, request)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(page.GetItems(), match) {
			return true, nil
		}
		if request.PageToken = page.GetNextPageToken(); request.PageToken == "" {
			return false, nil
		}
	}
}

// environmentError is err from EnvironmentService as the attempt's outcome. A request it refused had no effect, and is
// a refusal; any other failure leaves the attempt's outcome unknown, even a read's, as an attempt that has written can
// stop at a later read.
func environmentError(doing string, err error) error {
	switch refused := status.Convert(err); refused.Code() {
	case codes.InvalidArgument, codes.PermissionDenied, codes.Unauthenticated:
		return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ENVIRONMENT_REFUSED, "%s: %s", doing, refused.Message())
	}
	return fmt.Errorf("%w: %s: %w", worker.ErrOutcomeUnknown, doing, err)
}
