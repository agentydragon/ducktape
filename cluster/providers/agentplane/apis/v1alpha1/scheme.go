// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import "github.com/crossplane/crossplane-runtime/v2/pkg/resource"

var (
	_ resource.ModernManaged = &Identity{}
	_ resource.ManagedList   = &IdentityList{}
)

func init() {
	SchemeBuilder.Register(&Identity{}, &IdentityList{})
}
