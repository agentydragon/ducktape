// Package registration is a workload's credential registration as PolicyService stores it: who
// holds it, the Identity it acts as, the incarnation its holder accepts, and what the issuer
// reported. The requester writes the holder, subject and binding; only the issuer writes Status.
package registration

import (
	"errors"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/types"
)

var (
	ErrNotFound = errors.New("workload registration not found")
	// ErrChanged means the registration is no longer the revision a write named.
	ErrChanged = errors.New("workload registration changed")
	ErrExists  = errors.New("workload registration already exists")
)

// Registration is one workload's live registration. Namespace and Name are unique among live
// registrations; UID names this one incarnation of them.
type Registration struct {
	Namespace, Name string
	UID             uuid.UUID
	// Revision changes on every write; a write names the revision it read.
	Revision int64
	// Generation counts changes of Subject and Binding; the issuer reports against one.
	Generation int64
	Holder     Holder
	// Subject is the Identity the workload acts as, pinned by its UID.
	Subject Identity
	// Binding is nil for a standing workload.
	Binding Binding
	Status  Status
}

// Identity names an Identity in the policy namespace by name and UID.
type Identity struct {
	Name string
	UID  types.UID
}

// Holder is whose a registration is: an Environment, an ActionBox or a Standing workload. A
// registration's holder never changes; a requester never adopts another holder's registration.
type Holder interface{ isHolder() }

// Environment holds the registration of its own workload, named after it. Its teardown revokes it.
type Environment struct {
	Name string
	UID  types.UID
}

// ActionBox holds an Action Service box's registration, told apart by the delegated caller.
type ActionBox struct{ Caller Identity }

// Standing holds the registration of a standing workload, told apart by its declaration.
type Standing struct{ DeclarationUID types.UID }

func (Environment) isHolder() {}
func (ActionBox) isHolder()   {}
func (Standing) isHolder()    {}

// Binding is the incarnation a holder accepts: a Pod or a VMI.
type Binding interface{ Incarnation() Incarnation }

// Pod binds a Pod incarnation, including a Firecracker launcher Pod; it is also the caller's Pod.
type Pod struct {
	Name string
	UID  types.UID
}

// VMI binds a KubeVirt VirtualMachineInstance incarnation. Launcher, its virt-launcher Pod, is the
// caller's Pod; it is named once KubeVirt has created it, and stays for the VMI's life.
type VMI struct {
	UID      types.UID
	Launcher *Pod
}

func (p Pod) Incarnation() Incarnation { return PodIncarnation{UID: p.UID} }
func (v VMI) Incarnation() Incarnation { return VMIIncarnation{UID: v.UID} }

// Incarnation is the Pod or VMI a binding names, by UID alone: what a credential ID is accepted for.
type Incarnation interface{ isIncarnation() }

type (
	PodIncarnation struct{ UID types.UID }
	VMIIncarnation struct{ UID types.UID }
)

func (PodIncarnation) isIncarnation() {}
func (VMIIncarnation) isIncarnation() {}

// IncarnationOf is binding's incarnation, or nil for none.
func IncarnationOf(binding Binding) Incarnation {
	if binding == nil {
		return nil
	}
	return binding.Incarnation()
}

// CallerPod is the Pod a bound workload calls from: the bound Pod, or a VMI's launcher once named.
func CallerPod(binding Binding) *Pod {
	switch binding := binding.(type) {
	case Pod:
		return &binding
	case VMI:
		return binding.Launcher
	default:
		return nil
	}
}

// Status is what the issuer last reported. A new binding resets it to SecretName alone.
type Status struct {
	// ObservedGeneration is the Generation the issuer reported on; 0 before it has.
	ObservedGeneration int64
	CredentialID       string
	// SecretName holds the issued certificate. It outlives a reset as a hint, so a rotated
	// credential never reuses a standing workload's first, stable name.
	SecretName string
	// Accepted is the incarnation CredentialID was accepted for; nil before acceptance and for a
	// standing workload. A credential ID lives exactly as long as that acceptance.
	Accepted Incarnation
	// Ready is nil until the issuer reports.
	Ready *Condition
}

// Condition is the issuer's Ready outcome for ObservedGeneration.
type Condition struct {
	True            bool
	Reason, Message string
}

// URI is the SPIFFE ID of the credential the registration issues.
func (r Registration) URI() (string, error) {
	return workloadid.ID{Namespace: r.Namespace, Name: r.Name, CredentialID: r.Status.CredentialID}.URI()
}

// SameBinding reports whether a and b bind the same incarnation from the same caller Pod.
func SameBinding(a, b Binding) bool {
	if IncarnationOf(a) != IncarnationOf(b) {
		return false
	}
	pa, pb := CallerPod(a), CallerPod(b)
	return (pa == nil) == (pb == nil) && (pa == nil || *pa == *pb)
}
