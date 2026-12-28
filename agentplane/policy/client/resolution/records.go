package resolution

import (
	"regexp"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const StoragePoolRuleType = "storage_pool"

// AllIdentities requires the explicit selector alone. An empty or mixed subject
// must never become a grant to every Identity.
func AllIdentities(subject *resourcepb.Subject) bool {
	return proto.Equal(subject, &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}})
}

// StoragePoolRead recognizes only an unqualified grant to read the whole pool inventory.
// A selector or unknown field must never silently broaden a narrower grant.
func StoragePoolRead(rule *resourcepb.Rule) bool {
	return proto.Equal(rule, &resourcepb.Rule{Type: StoragePoolRuleType, Operations: []string{"read"}})
}

// PolicyService record vocabulary that the Policy Controller and every reader share.
const (
	// IdentityUIDLabel on a PolicyBinding names the UID of the one Identity incarnation that owns it: PolicyService
	// deletes the binding with that Identity, and a same-named successor inherits nothing. It is a label, not an
	// owner reference, so that the owner may be a record that is no Kubernetes object's metadata.uid.
	IdentityUIDLabel = "agentplane.allegedly.works/identity-uid"
	// IdentityOwnerAPIVersion is the API version of a legacy Identity owner reference on a PolicyBinding.
	IdentityOwnerAPIVersion = "agentplane.allegedly.works/v1alpha1"
	// UnresolvedCredentialUID marks a reference whose credential was absent when it was resolved.
	UnresolvedCredentialUID = "00000000-0000-0000-0000-000000000000"
	// PolicySetUnavailable is the reason of a condition saying a binding names a PolicySet its reader
	// cannot use, so one missing set reads the same in every reader's condition.
	PolicySetUnavailable = "PolicySetUnavailable"
	// ActionAutoApproveRuleType is the rule type of an Action auto-approval rule.
	ActionAutoApproveRuleType = "action_auto_approve"
)

// Ownership is shared by stored sets, bindings and credential definitions.
type Ownership interface {
	GetOwnerReferences() []*kubernetespb.OwnerReference
	GetEnvironmentOwner() *policypb.PolicyEnvironmentOwner
}

func HasOwner(record Ownership) bool {
	return record.GetEnvironmentOwner() != nil || len(record.GetOwnerReferences()) != 0
}

// ValidOwnership rejects ambiguous owner encodings and malformed Environment
// pins. Credential definitions have their own legacy ownership rules.
func ValidOwnership(record Ownership) bool {
	owner := record.GetEnvironmentOwner()
	return owner == nil || (len(record.GetOwnerReferences()) == 0 && canonicaluuid.Valid(owner.GetUid()))
}

// ValidGrantOwnership also rejects retired Sandbox references on sets and
// bindings. A matching Identity label does not authorize a retired grant.
func ValidGrantOwnership(record Ownership) bool {
	return ValidOwnership(record) && !slices.ContainsFunc(record.GetOwnerReferences(), func(ref *kubernetespb.OwnerReference) bool {
		return ref.GetKind() == reference.SandboxKind
	})
}

// MatchesUID reports whether a pinned UID names the live incarnation. The zero UID pins nothing.
func MatchesUID(pin, live string) bool {
	return pin != "" && pin != UnresolvedCredentialUID && pin == live
}

// Live reports whether an object with this expiresAt still grants at now. The Policy Controller
// deletes an expired object; until it does, the shared reader and the controller treat it as absent,
// so a controller outage does not extend a grant.
func Live(expiresAt *timestamppb.Timestamp, now time.Time) bool {
	return expiresAt == nil || now.Before(expiresAt.AsTime())
}

// EnvironmentTargetPinned rejects a target without a UID.
func EnvironmentTargetPinned(target *resourcepb.SandboxTarget) bool {
	return target.GetUid() != "" && target.GetUid() != UnresolvedCredentialUID
}

// EnvironmentTargetMatches reports whether a pinned target names this incarnation.
// A name on the target is authoring residue; only the UID matches.
func EnvironmentTargetMatches(target *resourcepb.SandboxTarget, uid string) bool {
	return EnvironmentTargetPinned(target) && target.GetUid() == uid
}

var executionProfileIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,199}$`)

// ValidExecutionProfileID accepts an absent execution profile or one that names a profile.
func ValidExecutionProfileID(policy *resourcepb.ActionPolicy) bool {
	return policy.ExecutionProfileId == nil || executionProfileIDPattern.MatchString(policy.GetExecutionProfileId())
}
