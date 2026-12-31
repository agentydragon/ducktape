package identitystore

import (
	"fmt"
	"log/slog"
	"slices"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
)

// dropMissingSetReferences removes from every PolicyBinding the references to PolicySets that no longer exist, which
// deletes left before DeletePolicySet refused while bindings grant a set. A binding that would keep no reference
// fails the migration instead of granting nothing.
func dropMissingSetReferences(p *PolicyTx) error {
	sets, err := objectPolicies(p.ctx, p.tx, Set)
	if err != nil {
		return err
	}
	live := make(map[string]bool, len(sets))
	for _, set := range sets {
		live[set.UID.String()] = true
	}
	bindings, err := objectPolicies(p.ctx, p.tx, Binding)
	if err != nil {
		return err
	}
	for _, record := range bindings {
		binding, ok := record.Proto.(*recordspb.PolicyBinding)
		if !ok {
			return fmt.Errorf("PolicyBinding %q holds a %T record", record.Name, record.Proto)
		}
		refs := binding.GetSpec().GetPolicySetRefs()
		kept := slices.DeleteFunc(slices.Clone(refs), func(ref *resourcepb.SetReference) bool { return !live[ref.GetUid()] })
		if len(kept) == len(refs) {
			continue
		}
		if len(kept) == 0 {
			return fmt.Errorf("PolicyBinding %q names only deleted PolicySets", record.Name)
		}
		binding.Spec.PolicySetRefs = kept
		binding.Generation++
		if err := p.Update(&record); err != nil {
			return err
		}
		slog.InfoContext(p.ctx, "Dropped references to deleted PolicySets", "binding", record.Name, "dropped", len(refs)-len(kept))
	}
	return nil
}
