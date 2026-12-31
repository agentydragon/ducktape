package store

import (
	"database/sql"
	"errors"
	"fmt"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
)

// SameIdentity compares Identity incarnations, nil meaning none.
func SameIdentity(left, right *identitypb.Identity) bool {
	if left == nil || right == nil {
		return left == right
	}
	return left.GetUid() != "" && left.GetUid() == right.GetUid()
}

type PodIdentity struct {
	Name, UID string
}

type ActionCorrelation struct {
	RequestID, ExecutionID string
}

// IdentityAttribution records a caller whose workload SVID named an Identity, and the Pod its
// accepted incarnation runs in, nil for a standing workload.
type IdentityAttribution struct {
	Identity *identitypb.Identity
	Pod      *PodIdentity
}

func (*IdentityAttribution) isAttribution() {}

// Attribution is the verified caller recorded with a row: an *IdentityAttribution or a
// *ServiceAttribution. Every Session and Dispatch records one.
type Attribution interface{ isAttribution() }

// Caller is a component, an ordinary Identity, or an Identity granted service scope for an Action.
type Caller interface{ isCaller() }

// IdentityCaller retains the authenticated actor even for operations on another Identity's Sessions.
// AdditionalOwners is resolved for one operation, never persisted or taken from a request.
type IdentityCaller struct {
	AdditionalOwners []*identitypb.Identity
	Identity         *identitypb.Identity
	// Proof is a workload, Action or tool host proof.
	Proof IdentityProof
}

// AdminActionCaller has service row scope for one admitted Action. It retains the effective Identity
// and the Action correlation instead of attributing a write to the service alone.
type AdminActionCaller struct {
	Identity *identitypb.Identity
	Proof    IdentityServiceDelegation
}

func (AdminActionCaller) isCaller() {}

// IdentityProof is how a call proved its Identity.
type IdentityProof interface{ isIdentityProof() }

// IdentitySVID is a workload whose own SVID named the Identity, with the Pod its accepted
// incarnation runs in, nil for a standing workload.
type IdentitySVID struct {
	Pod *PodIdentity
}

func (IdentitySVID) isIdentityProof() {}

func (IdentityCaller) isCaller() {}

func Privileged(caller Caller) bool {
	switch caller.(type) {
	case ServiceCaller, AdminActionCaller:
		return true
	default:
		return false
	}
}

// callerAttribution is the Attribution a row records for caller, nil for an internal write.
func callerAttribution(caller Caller) Attribution {
	switch c := caller.(type) {
	case ServiceCaller:
		return &ServiceAttribution{ActorSPIFFEID: c.SPIFFEID}
	case AdminActionCaller:
		return &ServiceAttribution{ActorSPIFFEID: c.Proof.ActorSPIFFEID, Identity: c.Identity, Action: &c.Proof.Action}
	case IdentityCaller:
		switch proof := c.Proof.(type) {
		case IdentitySVID:
			return &IdentityAttribution{Identity: c.Identity, Pod: proof.Pod}
		case IdentityHostDelegation:
			return &ServiceAttribution{ActorSPIFFEID: proof.ActorSPIFFEID, Identity: c.Identity}
		case IdentityServiceDelegation:
			return &ServiceAttribution{ActorSPIFFEID: proof.ActorSPIFFEID, Identity: c.Identity, Action: &proof.Action}
		default:
			return nil
		}
	default:
		return nil
	}
}

// ValidateCaller checks the attribution caller will record.
func ValidateCaller(caller Caller) error {
	if callerAttribution(caller) == nil {
		return errors.New("caller attribution is required")
	}
	switch c := caller.(type) {
	case ServiceCaller:
		return validateServiceAttribution(&ServiceAttribution{ActorSPIFFEID: c.SPIFFEID})
	case AdminActionCaller:
		return validateServiceAttribution(&ServiceAttribution{ActorSPIFFEID: c.Proof.ActorSPIFFEID, Identity: c.Identity, Action: &c.Proof.Action})
	case IdentityCaller:
		if c.Identity.GetUid() == "" {
			return errors.New("Identity caller requires a UID")
		}
		switch proof := c.Proof.(type) {
		case IdentitySVID:
			if proof.Pod != nil && (proof.Pod.Name == "" || proof.Pod.UID == "") {
				return errors.New("Identity caller has incomplete Pod provenance")
			}
		case IdentityHostDelegation:
			return validateServiceAttribution(&ServiceAttribution{ActorSPIFFEID: proof.ActorSPIFFEID, Identity: c.Identity})
		case IdentityServiceDelegation:
			if err := validateServiceAttribution(&ServiceAttribution{ActorSPIFFEID: proof.ActorSPIFFEID, Identity: c.Identity, Action: &proof.Action}); err != nil {
				return err
			}
		default:
			return errors.New("Identity caller has no proof")
		}
		return nil
	default:
		return fmt.Errorf("unknown Dispatcher caller %T", caller)
	}
}

// OwnerScope is the owner filter of the generated ForCaller queries: every Session for a privileged
// caller, otherwise Sessions executing as one of the caller's owner Identities.
type OwnerScope struct {
	Privileged bool
	UIDs       []string
}

func ScopeOf(caller Caller) OwnerScope {
	switch c := caller.(type) {
	case ServiceCaller, AdminActionCaller:
		return OwnerScope{Privileged: true}
	case IdentityCaller:
		var scope OwnerScope
		for _, owner := range append([]*identitypb.Identity{c.Identity}, c.AdditionalOwners...) {
			if owner.GetUid() == "" {
				continue
			}
			scope.UIDs = append(scope.UIDs, owner.GetUid())
		}
		return scope
	default:
		panic(fmt.Sprintf("unknown Dispatcher caller %T", caller))
	}
}

// scanAttribution reads a row's Identity attribution columns by UID, nil when none is recorded.
func scanAttribution(identityUID, podName, podUID sql.NullString) (Attribution, error) {
	if podName.Valid != podUID.Valid || podName.Valid && !identityUID.Valid {
		return nil, errors.New("Identity attribution is incomplete")
	}
	if !identityUID.Valid {
		return nil, nil
	}
	result := &IdentityAttribution{Identity: &identitypb.Identity{Uid: identityUID.String}}
	if podName.Valid {
		result.Pod = &PodIdentity{Name: podName.String, UID: podUID.String}
	}
	return result, nil
}
