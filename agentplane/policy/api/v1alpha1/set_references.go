package v1alpha1

import (
	"fmt"
	"slices"
)

// SetReferences converts a previous release's representation without resolving
// names. Empty pins stay empty and zero UUIDs stay unresolved.
func SetReferences(names []string, pins map[string]string) []SetReference {
	refs := make([]SetReference, len(names))
	for i, name := range names {
		refs[i] = SetReference{Name: name, UID: pins[name]}
	}
	return refs
}

func (s PolicyBindingSpec) References() []SetReference {
	if s.PolicySetRefs != nil {
		return s.PolicySetRefs
	}
	return SetReferences(s.PolicySets, s.PolicySetUIDs)
}

func (s ServiceAccountGrantSpec) References() []SetReference {
	if s.RoleSetRefs != nil {
		return s.RoleSetRefs
	}
	return SetReferences(s.RoleSets, s.RoleSetUIDs)
}

// Project the old fields for readers that predate field 5. Reject ambiguous
// writes instead of letting different releases authorize different targets.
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
