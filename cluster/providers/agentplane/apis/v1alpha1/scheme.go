// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import "github.com/crossplane/crossplane-runtime/v2/pkg/resource"

var (
	_ resource.ModernManaged = &EnvironmentTemplate{}
	_ resource.ManagedList   = &EnvironmentTemplateList{}
	_ resource.ModernManaged = &Identity{}
	_ resource.ManagedList   = &IdentityList{}
	_ resource.ModernManaged = &PolicyBinding{}
	_ resource.ManagedList   = &PolicyBindingList{}
	_ resource.ModernManaged = &PolicySet{}
	_ resource.ManagedList   = &PolicySetList{}
)

func init() {
	SchemeBuilder.Register(&StandingWorkloadRegistration{}, &StandingWorkloadRegistrationList{})
	SchemeBuilder.Register(&EnvironmentTemplate{}, &EnvironmentTemplateList{})
	SchemeBuilder.Register(&EgressCredential{}, &EgressCredentialList{})
	SchemeBuilder.Register(&ManagedServiceAccount{}, &ManagedServiceAccountList{}, &ServiceAccountGrant{}, &ServiceAccountGrantList{}, &KubernetesRoleSet{}, &KubernetesRoleSetList{})
	SchemeBuilder.Register(&Identity{}, &IdentityList{}, &PolicyBinding{}, &PolicyBindingList{}, &PolicySet{}, &PolicySetList{})
}
