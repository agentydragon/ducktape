package reader

import (
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"google.golang.org/protobuf/proto"
)

type (
	NumberedRule[R any] = resolution.NumberedRule[R]
	PolicySet[R any]    = resolution.PolicySet[R]
	Refusal             = resolution.Refusal
	Resolution[R any]   = resolution.Resolution[R]
)

// Index holds one reader's rules and the bindings that grant them, keyed by name. The policy
// watches update it, and each lookup reads its state under one lock.
type Index[R any] struct {
	mu       sync.RWMutex
	catalog  *resolution.Catalog[R]
	bindings map[string]*policypb.PolicyBinding
	// expiries fire a change at each binding's expiresAt, when it stops granting with no event.
	expiries map[string]*time.Timer
	// identities holds the UID of each live Identity in the policy namespace, by name.
	identities map[string]string
	namesByUID map[string]string
	// Keep the last observed identities through a watch outage for egress revocation checks.
	identitiesStale bool
	changed         chan struct{}
	now             func() time.Time
}

// NewIndex returns an empty Index of the rules whose type is ruleType, each read by parse.
func NewIndex[R any](ruleType string, parse func(*resourcepb.Rule) (R, error), extraTypes ...string) *Index[R] {
	return &Index[R]{
		catalog:    resolution.New(ruleType, parse, extraTypes...),
		bindings:   map[string]*policypb.PolicyBinding{},
		expiries:   map[string]*time.Timer{},
		identities: map[string]string{}, namesByUID: map[string]string{},
		changed: make(chan struct{}),
		now:     time.Now,
	}
}

// Changed closes after the next index mutation. Obtain it before reading to avoid missing a change.
func (i *Index[R]) Changed() <-chan struct{} {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.changed
}

// notifyChanged is called with mu held.
func (i *Index[R]) notifyChanged() {
	close(i.changed)
	i.changed = make(chan struct{})
}

// PutPolicySet adds or replaces a set. A set with a rule of this type that does not parse is
// refused whole: it grants nothing rather than part of what its author meant. Other readers' rule
// types are ignored.
func (i *Index[R]) PutPolicySet(set *policypb.PolicySet) {
	parsed := i.catalog.Parse(set)
	i.mu.Lock()
	defer i.mu.Unlock()
	defer i.notifyChanged()
	i.putPolicySet(set.GetIdentity().GetName(), parsed)
}

// putPolicySet is called with mu held.
func (i *Index[R]) putPolicySet(name string, parsed resolution.ParsedSet[R]) {
	if err := i.catalog.Replace(parsed); err != nil {
		slog.Warn("PolicySet refused", "policySet", name, "error", err)
	}
}

// replacePolicySets publishes a complete watch snapshot as one change.
func (i *Index[R]) replacePolicySets(sets []*policypb.PolicySet, removed []string) {
	parsed := make([]resolution.ParsedSet[R], len(sets))
	for n, set := range sets {
		parsed[n] = i.catalog.Parse(set)
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	defer i.notifyChanged()
	for _, name := range removed {
		i.catalog.Delete(name)
	}
	for n, set := range sets {
		i.putPolicySet(set.GetIdentity().GetName(), parsed[n])
	}
}

func (i *Index[R]) DeletePolicySet(name string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	defer i.notifyChanged()
	i.catalog.Delete(name)
}

// Resolve reports how the named sets stand.
func (i *Index[R]) Resolve(names []string) Resolution[R] {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.catalog.Resolve(names)
}

// PutBinding adds or replaces a binding. A binding grants while it exists and is live: the Policy
// Controller deletes it at expiry, and until then the index treats an expired one as absent.
func (i *Index[R]) PutBinding(binding *policypb.PolicyBinding) {
	i.mu.Lock()
	defer i.mu.Unlock()
	defer i.notifyChanged()
	i.stopExpiry(binding.GetIdentity().GetName())
	i.putBinding(binding)
}

// replaceBindings publishes a complete watch snapshot as one change.
func (i *Index[R]) replaceBindings(bindings []*policypb.PolicyBinding, removed []string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	defer i.notifyChanged()
	for _, name := range removed {
		i.stopExpiry(name)
		delete(i.bindings, name)
	}
	for _, binding := range bindings {
		i.stopExpiry(binding.GetIdentity().GetName())
		i.putBinding(binding)
	}
}

// putBinding is called with mu held.
func (i *Index[R]) putBinding(binding *policypb.PolicyBinding) {
	name := binding.GetIdentity().GetName()
	if !resolution.ValidGrantOwnership(binding) {
		// A malformed replacement must also withdraw the previous grant.
		delete(i.bindings, name)
		return
	}
	i.bindings[name] = proto.CloneOf(binding)
	if expiresAt := binding.GetSpec().GetExpiresAt(); expiresAt != nil {
		if remaining := expiresAt.AsTime().Sub(i.now()); remaining > 0 {
			var timer *time.Timer
			timer = time.AfterFunc(remaining, func() {
				i.mu.Lock()
				defer i.mu.Unlock()
				if i.expiries[name] == timer {
					delete(i.expiries, name)
					i.notifyChanged()
				}
			})
			i.expiries[name] = timer
		}
	}
}

func (i *Index[R]) DeleteBinding(name string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	defer i.notifyChanged()
	i.stopExpiry(name)
	delete(i.bindings, name)
}

// stopExpiry is called with mu held.
func (i *Index[R]) stopExpiry(name string) {
	if timer, ok := i.expiries[name]; ok {
		timer.Stop()
		delete(i.expiries, name)
	}
}

// PutIdentity records the UID of a live Identity. A binding names an Identity lookup only while the
// Identity of its name has the lookup's UID.
func (i *Index[R]) PutIdentity(identity auth.Identity) {
	i.mu.Lock()
	defer i.mu.Unlock()
	defer i.notifyChanged()
	delete(i.namesByUID, i.identities[identity.Name])
	i.identities[identity.Name] = identity.UID
	i.namesByUID[identity.UID] = identity.Name
}

func (i *Index[R]) DeleteIdentity(name string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	defer i.notifyChanged()
	delete(i.namesByUID, i.identities[name])
	delete(i.identities, name)
}

// Subject is who a lookup asks about: a ServiceAccount or an Identity. A binding names exactly one
// kind of subject, so a lookup of one kind never finds a binding of the other.
type Subject interface{ subject() }

// ServiceAccount is a Kubernetes ServiceAccount, as the caller authenticated. It names the bindings
// whose subject is that ServiceAccount.
type ServiceAccount struct {
	Namespace string
	Name      string
}

// Identity is one incarnation of an Identity in the policy namespace: its name and UID. It names the
// bindings pinned to that UID and those for all Identities, only while that incarnation is live.
//
// UID fencing protects stale principals: a credential of a deleted incarnation gains nothing from a
// same-named successor. A binding with a retired Identity owner reference fails closed; it cannot
// become an unowned, name-following grant. A subject UID fences declarative bindings independently of ownership.
//
// The WorkloadCredential resolver yields Identity subjects (agentplane/docs/workload_authentication.md,
// "How a verifier resolves a peer").
type Identity auth.Identity

func (ServiceAccount) subject() {}
func (Identity) subject()       {}

// Grant is one binding naming the caller, and the sets with rules of this type it grants.
type Grant[R any] struct {
	Binding string
	Sets    []PolicySet[R]
}

// Grants returns the bindings that give the caller rules of this type, in binding-name order. A
// binding names its sets in grant order; a missing or refused set takes nothing from the others,
// and a set with no rules of this type is another reader's and grants this one nothing.
func (i *Index[R]) Grants(caller Subject) []Grant[R] {
	i.mu.RLock()
	defer i.mu.RUnlock()
	if _, identity := caller.(Identity); identity && i.identitiesStale {
		return nil
	}
	return i.knownGrants(caller)
}

// KnownGrants is for rechecking traffic already admitted. It applies locally known changes and
// expiries during an outage using the last observed Identities. Admission must use Grants.
func (i *Index[R]) KnownGrants(caller Subject) []Grant[R] {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.knownGrants(caller)
}

// IdentityByUID resolves a policy query against the last observed Identity view.
// As for explicitly named queries, Bindings independently checks liveness and freshness.
func (i *Index[R]) IdentityByUID(uid string) Identity {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return Identity{Name: i.namesByUID[uid], UID: uid}
}

// KnowsIdentity reports whether the last observed view contains this Identity incarnation.
func (i *Index[R]) KnowsIdentity(caller Identity) bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.knowsIdentity(caller)
}

func (i *Index[R]) knowsIdentity(caller Identity) bool {
	live, ok := i.identities[caller.Name]
	return ok && resolution.MatchesUID(caller.UID, live)
}

func (i *Index[R]) knownGrants(caller Subject) []Grant[R] {
	var granted []Grant[R]
	for _, name := range i.naming(caller) {
		var sets []PolicySet[R]
		for _, set := range i.catalog.ResolvePinned(i.bindings[name].GetSpec().GetPolicySetRefs()).Sets {
			if len(set.Rules) > 0 {
				sets = append(sets, set)
			}
		}
		if len(sets) > 0 {
			granted = append(granted, Grant[R]{Binding: name, Sets: sets})
		}
	}
	return granted
}

// BindingResolution is a binding and how the sets it names stand.
type BindingResolution[R any] struct {
	Binding *policypb.PolicyBinding
	Resolution[R]
}

// Bindings returns every binding naming the subject, in binding-name order, with how the sets it
// names stand, including a binding that grants this reader nothing.
func (i *Index[R]) Bindings(subject Subject) []BindingResolution[R] {
	i.mu.RLock()
	defer i.mu.RUnlock()
	if _, identity := subject.(Identity); identity && i.identitiesStale {
		return nil
	}
	var found []BindingResolution[R]
	for _, name := range i.naming(subject) {
		binding := i.bindings[name]
		found = append(found, BindingResolution[R]{Binding: proto.CloneOf(binding), Resolution: i.catalog.ResolvePinned(binding.GetSpec().GetPolicySetRefs())})
	}
	return found
}

// naming is the names of the live bindings naming the subject, sorted.
func (i *Index[R]) naming(subject Subject) []string {
	var names []string
	now := i.now()
	for name, binding := range i.bindings {
		if i.names(binding, subject) && resolution.Live(binding.GetSpec().GetExpiresAt(), now) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// names reports whether a binding's subject is the lookup's.
func (i *Index[R]) names(binding *policypb.PolicyBinding, subject Subject) bool {
	bound := binding.GetSpec().GetSubject()
	if bound.GetAllIdentities() {
		caller, ok := subject.(Identity)
		return ok && i.knowsIdentity(caller) && resolution.AllIdentities(bound) &&
			!resolution.HasOwner(binding) && binding.GetLabels()[resolution.IdentityUIDLabel] == "" &&
			binding.GetSubjectIdentityUid() == ""
	}
	switch subject := subject.(type) {
	case ServiceAccount:
		return subject.Namespace != "" && subject.Name != "" && bound.GetSelector() == nil && bound.GetNamespace() == subject.Namespace && bound.GetName() == subject.Name
	case Identity:
		if !i.knowsIdentity(subject) || bound.GetNamespace() != "" || bound.GetName() != "" ||
			bound.GetIdentity() == nil || bound.GetIdentity().GetName() != "" || !resolution.MatchesUID(bound.GetIdentity().GetUid(), subject.UID) {
			return false
		}
		// Reject legacy Identity owner references that disagree with the label or subject so a stale
		// binding cannot become an unowned, name-following grant.
		ownerUID := binding.GetLabels()[resolution.IdentityUIDLabel]
		for _, owner := range binding.GetOwnerReferences() {
			if owner.GetKind() == "Identity" {
				if owner.GetApiVersion() != resolution.IdentityOwnerAPIVersion || owner.GetName() != subject.Name ||
					owner.GetUid() == "" || owner.GetUid() != ownerUID {
					return false
				}
			}
		}
		return ownerUID == "" || ownerUID == subject.UID
	default:
		panic(fmt.Sprintf("unknown subject %T", subject))
	}
}
