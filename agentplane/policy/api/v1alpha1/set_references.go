package v1alpha1

// RequestedSets leaves resolution to the Policy Controller's writer transaction.
func RequestedSets(names []string) []SetReference {
	refs := make([]SetReference, len(names))
	for i, name := range names {
		refs[i].Name = name
	}
	return refs
}
