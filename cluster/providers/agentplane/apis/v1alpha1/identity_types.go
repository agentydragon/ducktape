// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
)

// IdentityParameters describe the Agentplane Identity record to create. The record's name is the
// object's external name, which defaults to metadata.name and cannot change after creation.
type IdentityParameters struct {
	// Description says who this agent is, for the operator. It cannot change after creation: the provider
	// refuses the change, since a new description would need a new record with a new UID.
	// +kubebuilder:validation:MinLength=1
	Description string `json:"description"`
	// OperatorLogin links this Identity to an exact OIDC issuer and subject. It cannot change after creation.
	OperatorLogin *OperatorLogin `json:"operatorLogin,omitempty"`
}

// OperatorLogin is the exact OIDC login paired with this Identity.
type OperatorLogin struct {
	// +kubebuilder:validation:MinLength=1
	Issuer string `json:"issuer"`
	// +kubebuilder:validation:MinLength=1
	Subject string `json:"subject"`
}

// IdentityObservation records which record this object created. The UID is what tells it from another
// caller's record of the same name.
type IdentityObservation struct {
	// Name is the record's name; deletion uses it, not the current external name.
	Name string `json:"name,omitempty"`
	// UID is the record's own UID, not metadata.uid: the incarnation PolicyService's other callers pin.
	UID string `json:"uid,omitempty"`
}

// An IdentitySpec defines the desired state of an Identity.
type IdentitySpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              IdentityParameters `json:"forProvider"`
}

// An IdentityStatus represents the observed state of an Identity.
type IdentityStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 IdentityObservation `json:"atProvider,omitempty"`
}

// An Identity manages an Agentplane Identity record through PolicyService's ordinary Identity RPCs. The provider
// connects with its own service SVID and uses no ProviderConfig; spec.providerConfigRef is ignored.
// Deleting the object deletes the record, which PolicyService refuses while claims name it; the
// object then stays held by its finalizer until they are released.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="UID",type="string",JSONPath=".status.atProvider.uid"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,agentplane}
type Identity struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   IdentitySpec   `json:"spec"`
	Status IdentityStatus `json:"status,omitempty"`
}

// IdentityList contains a list of Identity.
// +kubebuilder:object:root=true
type IdentityList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Identity `json:"items"`
}
