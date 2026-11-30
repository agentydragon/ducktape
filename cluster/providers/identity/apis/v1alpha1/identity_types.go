// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
)

// IdentityParameters describe the Agentplane Identity record to declare. The record's name is the
// object's external name, which defaults to metadata.name and cannot change after creation.
type IdentityParameters struct {
	// Description says who this agent is, for the operator.
	// +kubebuilder:validation:MinLength=1
	Description string `json:"description"`
}

// IdentityObservation records what the provider last declared. PolicyService offers the provider
// no read, so these are the declaration's own answers, not an independent observation.
type IdentityObservation struct {
	// Name is the declared record's name; withdrawal uses it, not the current external name.
	Name string `json:"name,omitempty"`
	// UID is the record's own UID, not metadata.uid: the incarnation PolicyService's other callers pin.
	UID string `json:"uid,omitempty"`
	// Description is the description last declared.
	Description string `json:"description,omitempty"`
	// Withdrawn is set once the record was withdrawn, so the object's finalizer can go.
	Withdrawn bool `json:"withdrawn,omitempty"`
}

// An IdentitySpec defines the desired state of an Identity declaration.
type IdentitySpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              IdentityParameters `json:"forProvider"`
}

// An IdentityStatus represents the observed state of an Identity declaration.
type IdentityStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 IdentityObservation `json:"atProvider,omitempty"`
}

// An Identity declares an Agentplane Identity record through PolicyService. The provider
// connects with its own service SVID and uses no ProviderConfig; spec.providerConfigRef is ignored.
// Deleting the object withdraws the record, which PolicyService refuses while claims name it; the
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
