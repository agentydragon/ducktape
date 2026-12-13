package rpc

import (
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/resolution"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
)

// egressDiagnostics builds the same parsed set index as enforcement, over one catalog
// snapshot. The callback projects resolution without starting watches or reporting status.
func egressDiagnostics(records []identitystore.PolicyRecord) (func(*policypb.PolicyBinding), error) {
	ruleTypes := resources.EgressRuleTypes()
	catalog := resolution.New(ruleTypes[0], resources.ParseRule, ruleTypes[1:]...)
	identities := make(map[string]*policypb.PolicyResourceIdentity, len(records))
	for _, record := range records {
		var set policyapi.PolicySet
		if err := record.Decode(&set); err != nil {
			return nil, err
		}
		_ = catalog.Replace(catalog.Parse(&set)) // Refusals are retained in the catalog and reported per binding.
		identities[set.Name] = identity(set.ObjectMeta)
	}
	return func(binding *policypb.PolicyBinding) {
		spec := binding.GetSpec()
		var refs []policyapi.SetReference
		for _, ref := range spec.GetPolicySetRefs() {
			refs = append(refs, policyapi.SetReference{Name: ref.GetName(), UID: ref.GetUid()})
		}
		if refs == nil {
			refs = policyapi.SetReferences(spec.GetPolicySets(), spec.GetPolicySetUids())
		}
		resolved := catalog.ResolvePinned(refs)
		diagnostics := &policypb.EgressBindingDiagnostics{MissingSets: resolved.Missing}
		for _, set := range resolved.Refused {
			diagnostics.InvalidSets = append(diagnostics.InvalidSets, &policypb.EgressBindingDiagnostics_InvalidSet{
				Identity: identities[set.Set], Generation: set.Generation, Reason: set.Reason,
			})
		}
		for _, set := range resolved.Sets {
			entry := &policypb.EgressBindingDiagnostics_ResolvedSet{Identity: identities[set.Name], Generation: set.Generation}
			for _, rule := range set.Rules {
				entry.RuleIndices = append(entry.RuleIndices, uint32(rule.Number))
			}
			diagnostics.ResolvedSets = append(diagnostics.ResolvedSets, entry)
		}
		binding.EgressDiagnostics = diagnostics
	}, nil
}
