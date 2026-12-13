package v1alpha1

// ReferenceResolvePolicy controls when the provider resolves a name-based reference to a record UID.
type ReferenceResolvePolicy string

const (
	// ReferenceResolveIfNotPresent pins a reference on its first successful resolution.
	ReferenceResolveIfNotPresent ReferenceResolvePolicy = "IfNotPresent"
	// ReferenceResolveAlways resolves the reference again on each reconciliation.
	ReferenceResolveAlways ReferenceResolvePolicy = "Always"
)

// ReferencePolicy follows Crossplane's policy.resolve shape for a provider-resolved reference.
type ReferencePolicy struct {
	// Resolve selects when to resolve the reference. Omission defaults to IfNotPresent.
	// +kubebuilder:validation:Enum=IfNotPresent;Always
	Resolve ReferenceResolvePolicy `json:"resolve,omitempty"`
}

// PolicyBindingReferencePolicies overrides resolution for the references in a PolicyBinding.
type PolicyBindingReferencePolicies struct {
	// Identity controls resolution of subject.identity.
	Identity *ReferencePolicy `json:"identity,omitempty"`
	// PolicySets controls resolution for each name in forProvider.policySets.
	PolicySets map[string]ReferencePolicy `json:"policySets,omitempty"`
}

// StandingWorkloadRegistrationReferencePolicies controls resolution of the registered Identity.
type StandingWorkloadRegistrationReferencePolicies struct {
	// Identity controls resolution of forProvider.identityName.
	Identity *ReferencePolicy `json:"identity,omitempty"`
}

// PolicySetReferencePolicies overrides resolution for the references in a PolicySet.
type PolicySetReferencePolicies struct {
	// Credentials controls resolution for each credentialRef.name in forProvider.rules.
	Credentials map[string]ReferencePolicy `json:"credentials,omitempty"`
}

// ServiceAccountGrantReferencePolicies overrides resolution for a ServiceAccountGrant's RoleSets.
type ServiceAccountGrantReferencePolicies struct {
	// RoleSets controls resolution for each name in forProvider.roleSets.
	RoleSets map[string]ReferencePolicy `json:"roleSets,omitempty"`
}
