// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import "github.com/crossplane/crossplane-runtime/v2/pkg/resource"

var (
	_ resource.ModernManaged            = &Installation{}
	_ resource.ManagedList              = &InstallationList{}
	_ resource.ProviderConfig           = &ProviderConfig{}
	_ resource.ProviderConfig           = &ClusterProviderConfig{}
	_ resource.TypedProviderConfigUsage = &ProviderConfigUsage{}
	_ resource.ProviderConfigUsageList  = &ProviderConfigUsageList{}
)

func init() {
	SchemeBuilder.Register(&LongLivedAccessToken{}, &LongLivedAccessTokenList{})
	SchemeBuilder.Register(&User{}, &UserList{})
	SchemeBuilder.Register(&Installation{}, &InstallationList{})
	SchemeBuilder.Register(&ProviderConfig{}, &ProviderConfigList{})
	SchemeBuilder.Register(&ProviderConfigUsage{}, &ProviderConfigUsageList{})
	SchemeBuilder.Register(&ClusterProviderConfig{}, &ClusterProviderConfigList{})
}
