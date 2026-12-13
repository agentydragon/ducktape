package v1alpha1

import (
	"fmt"
	"slices"
)

// RequestedSets leaves resolution to the Policy Controller's writer transaction.
func RequestedSets(names []string) []SetReference {
	refs := make([]SetReference, len(names))
	for i, name := range names {
		refs[i].Name = name
	}
	return refs
}

// Project direct references into the Crossplane declaration fields. Reject
// contradictory declarations before applying per-reference resolution policy.
func project(refs []SetReference, names *[]string, pins *map[string]string) error {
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

func (s *PolicyBindingSpec) ProjectReferences() error {
	return project(s.PolicySetRefs, &s.PolicySets, &s.PolicySetUIDs)
}

func (s *ServiceAccountGrantSpec) ProjectReferences() error {
	return project(s.RoleSetRefs, &s.RoleSets, &s.RoleSetUIDs)
}
