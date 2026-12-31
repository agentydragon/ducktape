// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import "github.com/crossplane/crossplane-runtime/v2/pkg/resource"

var (
	_ resource.ModernManaged = &Volume{}
	_ resource.ManagedList   = &VolumeList{}
	_ resource.ModernManaged = &StoragePool{}
	_ resource.ManagedList   = &StoragePoolList{}
	_ resource.ModernManaged = &Identity{}
	_ resource.ManagedList   = &IdentityList{}
	_ resource.ModernManaged = &PolicyBinding{}
	_ resource.ManagedList   = &PolicyBindingList{}
	_ resource.ModernManaged = &PolicySet{}
	_ resource.ManagedList   = &PolicySetList{}
)

func init() {
	SchemeBuilder.Register(&StandingWorkloadRegistration{}, &StandingWorkloadRegistrationList{})
	SchemeBuilder.Register(&StoragePool{}, &StoragePoolList{}, &Volume{}, &VolumeList{})
	SchemeBuilder.Register(&EgressCredential{}, &EgressCredentialList{})
	SchemeBuilder.Register(&Identity{}, &IdentityList{}, &PolicyBinding{}, &PolicyBindingList{}, &PolicySet{}, &PolicySetList{})
}
