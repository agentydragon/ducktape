// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import (
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +kubebuilder:validation:XValidation:rule="has(self.policySets) || has(self.policySetRefs)",message="Specify PolicySets by name or UID."
type PolicyBindingParameters struct {
	// The subject this binding grants to. Native bindings also carry a ServiceAccount subject's UID so
	// that recreating a same-named account replaces the grant.
	Subject policyapi.Subject `json:"subject"`
	// PolicySet names in this binding's namespace.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	PolicySets []string `json:"policySets,omitempty"`
	// The Policy Controller deletes the binding at this instant. Do not set it on a GitOps-owned binding,
	// which GitOps would recreate.
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`
	// PolicySetUIDs records the incarnation of each named set. A missing target
	// stays unresolved until the binding is explicitly updated.
	PolicySetUIDs map[string]string `json:"policySetUids,omitempty"`
	// PolicySetRefs can specify ordered UID-only pins without a parallel list of names.
	// +kubebuilder:validation:MinItems=1
	PolicySetRefs []policyapi.SetReference `json:"policySetRefs,omitempty"`
}

type PolicyBindingSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              PolicyBindingParameters         `json:"forProvider"`
	ReferencePolicies        *PolicyBindingReferencePolicies `json:"referencePolicies,omitempty"`
}

type PolicyBindingStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 RecordObservation `json:"atProvider,omitempty"`
	// Resolution hints for UID-only bindings, keyed by the stored target UID.
	IdentityNames  map[string]string `json:"identityNames,omitempty"`
	PolicySetNames map[string]string `json:"policySetNames,omitempty"`
}

// PolicyBinding manages one PolicyService PolicyBinding named by metadata.name. The provider connects with its own
// service SVID and ignores spec.providerConfigRef.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="UID",type="string",JSONPath=".status.atProvider.uid"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,agentplane}
type PolicyBinding struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              PolicyBindingSpec   `json:"spec"`
	Status            PolicyBindingStatus `json:"status,omitempty"`
}

func (cr *PolicyBinding) RecordObservation() *RecordObservation { return &cr.Status.AtProvider }

// +kubebuilder:object:root=true
type PolicyBindingList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PolicyBinding `json:"items"`
}
