package v1alpha1

import (
	"fmt"
	"slices"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
)

// projectSetReferences reconciles the equivalent Crossplane declaration forms. It preserves the
// references' order and duplicates and rejects contradictory names or UID pins.
func projectSetReferences(refs []policyapi.SetReference, names *[]string, pins *map[string]string) error {
	if refs == nil {
		for name := range *pins {
			if !slices.Contains(*names, name) {
				return fmt.Errorf("UID supplied for unreferenced set %q", name)
			}
		}
		return nil
	}
	if len(*names) != 0 && len(*names) != len(refs) {
		return fmt.Errorf("set reference count disagrees with names")
	}
	projected := make([]string, len(refs))
	uids := make(map[string]string, len(refs))
	for i, ref := range refs {
		if len(*names) != 0 && (*names)[i] != ref.Name {
			return fmt.Errorf("set reference %d disagrees with name", i)
		}
		if uid, ok := uids[ref.Name]; ok && uid != ref.UID {
			return fmt.Errorf("conflicting UIDs for set %q", ref.Name)
		}
		projected[i] = ref.Name
		uids[ref.Name] = ref.UID
	}
	for name, uid := range *pins {
		if value, ok := uids[name]; !ok || uid != value {
			return fmt.Errorf("set reference %q disagrees with UID map", name)
		}
	}
	*names, *pins = projected, uids
	return nil
}

// ProjectReferences resolves equivalent Crossplane declaration fields to one ordered list of
// set names and explicit UID pins before the provider applies its per-reference resolution policy.
func (s *PolicyBindingParameters) ProjectReferences() error {
	return projectSetReferences(s.PolicySetRefs, &s.PolicySets, &s.PolicySetUIDs)
}

func (s *ServiceAccountGrantParameters) ProjectReferences() error {
	return projectSetReferences(s.RoleSetRefs, &s.RoleSets, &s.RoleSetUIDs)
}
