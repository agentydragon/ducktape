// Package informer keeps the Action Service's policy Index current through PolicyService: the auto-approval rules of
// the policy namespace's PolicySets, the PolicyBindings that grant them, and its Identities.
package informer

import (
	"context"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policies"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess/adminrule"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
)

// Index is what the Action Service reads of the API server to admit a caller and decide its requests. Its writer is
// the Informer; readers take the state of one moment.
type Index struct {
	Rules  *reader.Index[policies.Policy]
	admins *reader.Index[adminrule.Rule]
	// Health covers the policy namespace's PolicySets, PolicyBindings and Identities.
	Health *watchhealth.Health
	// Identities resolves Identity UIDs to names for display only; authorization
	// never consults a name.
	Identities *identitycache.Cache
}

// NewIndex returns an empty Index. It is unavailable until an Informer has listed every kind, and while any kind fails
// to list or watch. patternBudget bounds argument_schema policies' regex matches.
func NewIndex(patternBudget time.Duration) *Index {
	parse := func(rule *resourcepb.Grant) (policies.Policy, error) { return policies.ParseRule(rule, patternBudget) }
	return &Index{
		Rules:  reader.NewIndex(func(g *resourcepb.Grant) bool { return g.GetAutoApprove() != nil }, parse),
		admins: adminaccess.NewIndex(), Health: watchhealth.New(),
	}
}

// PolicyHealth returns a signal for the next health change and the current availability.
// Subscribe first so recovery between the two reads cannot leave a caller asleep.
func (i *Index) PolicyHealth() (changed <-chan struct{}, available bool) {
	changed = i.Health.Changed()
	return changed, i.Health.Available()
}

// AdmitsIdentity reports whether an Identity incarnation may call the service: a live PolicyBinding of the policy
// namespace names it now, which the Index answers only while that Identity of that UID exists. Nothing is admitted
// while the Index is unavailable (available false), so a replica that cannot reach PolicyService refuses every caller
// rather than serve a picture it cannot vouch for. Every refusal is logged.
func (i *Index) AdmitsIdentity(identity auth.Identity) (admitted, available bool) {
	if !i.Health.Available() {
		slog.Warn("workload SVID refused: the policy index is unavailable", "identity", identity.Name, "uid", identity.UID)
		return false, false
	}
	if len(i.Rules.Bindings(reader.Identity{UID: identity.UID})) == 0 {
		slog.Warn("workload SVID refused: no live PolicyBinding names the Identity", "identity", identity.Name, "uid", identity.UID)
		return false, true
	}
	return true, true
}

// ActionAdmin reports a current grant to act as an admin on this service.
func (i *Index) ActionAdmin(identity auth.Identity) bool {
	return i.Health.Available() && adminaccess.Granted(i.admins, reader.Identity{UID: identity.UID}, resourcepb.AdminAccess_SERVICE_ACTIONS)
}

// IdentityForOperator resolves a trusted login in the local WatchIdentities snapshot.
func (i *Index) IdentityForOperator(issuer, subject string) (auth.Identity, bool, error) {
	return i.Identities.Snapshot().LookupOIDCLogin(identitycache.OIDCLogin{Issuer: issuer, Subject: subject})
}

// OperatorForIdentity returns the verified login an Identity requires to approve its use.
func (i *Index) OperatorForIdentity(uid string) (store.OperatorPrincipal, bool, error) {
	login, found, err := i.Identities.Snapshot().OIDCLoginFor(uid)
	return store.OperatorPrincipal{Issuer: login.Issuer, Subject: login.Subject}, found, err
}

// Resolve is the Identity's PolicyBindings in name order, each with how the sets it names stand, and whether the Index
// was available to read them: nothing when it was not. The Policy Controller deletes a binding at expiry. Admission
// and the policy views read this one resolution, so what a view reports and what admission decides cannot drift.
func (i *Index) Resolve(subject reader.Identity) ([]reader.BindingResolution[policies.Policy], bool) {
	if !i.Health.Available() {
		return nil, false
	}
	return i.Rules.Bindings(subject), true
}

// ResolveBindings is the caller's PolicyBindings as admission decides from them, in name order, each with the sets it
// names that exist and parse; a missing or refused set contributes nothing. Nothing while the Index is unavailable, so
// every request then waits for an operator.
func (i *Index) ResolveBindings(caller reader.Identity) []policies.Binding {
	resolved, _ := i.Resolve(caller)
	var bindings []policies.Binding
	for _, bound := range resolved {
		binding := policies.Binding{
			Namespace: bound.Binding.GetIdentity().GetNamespace(), Name: bound.Binding.GetIdentity().GetName(),
			ResourceVersion: bound.Binding.GetResourceVersion(),
		}
		for _, set := range bound.Sets {
			binding.PolicySets = append(binding.PolicySets, policies.PolicySet{
				Namespace: bound.Binding.GetIdentity().GetNamespace(), Name: set.Name, Generation: set.Generation, Policies: set.Rules,
			})
		}
		bindings = append(bindings, binding)
	}
	return bindings
}

// Informer fills an Index from PolicyService.
type Informer struct{ watches *reader.Watches }

// New returns an Informer of the Index that is idle until Run. policyNamespace holds the PolicySets and PolicyBindings;
// identities is where the Index follows their subjects' Identities.
func New(policy policypb.PolicyServiceClient, index *Index, policyNamespace string, identities *identitycache.Cache) (*Informer, error) {
	index.Identities = identities
	watches := reader.NewWatches(index.Health)
	policyWatches, err := reader.WatchPolicy(watches, policy, policyNamespace, identities)
	if err != nil {
		return nil, err
	}
	reader.WatchRules(policyWatches, index.Rules)
	reader.WatchRules(policyWatches, index.admins)
	return &Informer{watches: watches}, nil
}

// Run lists and watches until ctx is done; see reader.Watches.Run.
func (i *Informer) Run(ctx context.Context) { i.watches.Run(ctx) }
