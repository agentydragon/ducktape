package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
)

// SameIdentity compares Identity incarnations, nil meaning none.
func SameIdentity(left, right *identitypb.Identity) bool {
	if left == nil || right == nil {
		return left == right
	}
	return left.GetName() == right.GetName() && left.GetUid() == right.GetUid()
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
// *ServiceAttribution. A row written only with legacy ServiceAccount or delegated-Identity
// attribution reads as unattributed (nil) and cannot wake.
type Attribution interface{ isAttribution() }

// Caller is an admitted Dispatcher caller: a ServiceCaller or an IdentityCaller.
type Caller interface{ isCaller() }

// IdentityCaller retains the authenticated actor even for operations on another Identity's Sessions.
// AdditionalOwners is resolved for one operation, never persisted or taken from a request.
type IdentityCaller struct {
	AdditionalOwners []*identitypb.Identity
	Identity         *identitypb.Identity
	// Proof is an IdentitySVID or an IdentityServiceDelegation.
	Proof IdentityProof
}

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
	// Only exact configured component callers construct ServiceCaller.
	_, ok := caller.(ServiceCaller)
	return ok
}

// callerAttribution is the Attribution a row records for caller, nil for an internal write.
func callerAttribution(caller Caller) Attribution {
	switch c := caller.(type) {
	case ServiceCaller:
		return &ServiceAttribution{ActorSPIFFEID: c.SPIFFEID}
	case IdentityCaller:
		switch proof := c.Proof.(type) {
		case IdentitySVID:
			return &IdentityAttribution{Identity: c.Identity, Pod: proof.Pod}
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
	case IdentityCaller:
		if c.Identity.GetName() == "" || c.Identity.GetUid() == "" {
			return errors.New("Identity caller requires a name and UID")
		}
		switch proof := c.Proof.(type) {
		case IdentitySVID:
			if proof.Pod != nil && (proof.Pod.Name == "" || proof.Pod.UID == "") {
				return errors.New("Identity caller has incomplete Pod provenance")
			}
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

// OwnerScope is the SQL condition limiting Session rows (columns qualified by prefix) to those caller
// may read, with its arguments numbered from next.
func OwnerScope(caller Caller, prefix string, next int) (string, []any) {
	switch c := caller.(type) {
	case ServiceCaller:
		return "TRUE", nil
	case IdentityCaller:
		var terms []string
		var args []any
		for _, owner := range append([]*identitypb.Identity{c.Identity}, c.AdditionalOwners...) {
			terms = append(terms, fmt.Sprintf("(%[3]sexecution_identity_name=$%[1]d AND %[3]sexecution_identity_uid::text=$%[2]d)", next, next+1, prefix))
			args = append(args, owner.GetName(), owner.GetUid())
			next += 2
		}
		if len(terms) == 1 {
			return terms[0], args
		}
		return "(" + strings.Join(terms, " OR ") + ")", args
	default:
		panic(fmt.Sprintf("unknown Dispatcher caller %T", caller))
	}
}

// identityAttributionValues are the identity attribution columns of a row attribution records.
func identityAttributionValues(attribution Attribution) []any {
	identity, ok := attribution.(*IdentityAttribution)
	if !ok {
		return []any{nil, nil, nil, nil}
	}
	var podName, podUID any
	if identity.Pod != nil {
		podName, podUID = identity.Pod.Name, identity.Pod.UID
	}
	return []any{identity.Identity.GetName(), identity.Identity.GetUid(), podName, podUID}
}

// scanAttribution reads a row's Identity attribution columns, nil when none is recorded.
func scanAttribution(identityName, identityUID, podName, podUID sql.NullString) (Attribution, error) {
	if identityName.Valid != identityUID.Valid || podName.Valid != podUID.Valid || podName.Valid && !identityName.Valid {
		return nil, errors.New("Identity attribution is incomplete")
	}
	if !identityName.Valid {
		return nil, nil
	}
	result := &IdentityAttribution{Identity: &identitypb.Identity{Name: identityName.String, Uid: identityUID.String}}
	if podName.Valid {
		result.Pod = &PodIdentity{Name: podName.String, UID: podUID.String}
	}
	return result, nil
}
