package resolution

import (
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// AllIdentities requires the explicit selector alone. An empty or mixed subject
// must never become a grant to every Identity.
func AllIdentities(subject *resourcepb.Subject) bool {
	return proto.Equal(subject, &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}})
}

// PolicyService record vocabulary that the Policy Controller and every reader share.
const (
	// IdentityUIDLabel on a PolicyBinding names the UID of the one Identity incarnation that owns it: PolicyService
	// deletes the binding with that Identity, and a same-named successor inherits nothing. It is a label, not an
	// owner reference, so that the owner may be a record that is no Kubernetes object's metadata.uid.
	IdentityUIDLabel = "agentplane.allegedly.works/identity-uid"
	// UnresolvedCredentialUID marks a reference whose credential was absent when it was resolved.
	UnresolvedCredentialUID = "00000000-0000-0000-0000-000000000000"
	// PolicySetUnavailable is the reason of a condition saying a binding names a PolicySet its reader
	// cannot use, so one missing set reads the same in every reader's condition.
	PolicySetUnavailable = "PolicySetUnavailable"
)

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
func EnvironmentTargetPinned(target *resourcepb.EnvironmentTarget) bool {
	return target.GetUid() != "" && target.GetUid() != UnresolvedCredentialUID
}

// EnvironmentTargetMatches reports whether a pinned target names this incarnation.
// A name on the target is authoring residue; only the UID matches.
func EnvironmentTargetMatches(target *resourcepb.EnvironmentTarget, uid string) bool {
	return EnvironmentTargetPinned(target) && target.GetUid() == uid
}
