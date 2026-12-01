// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import (
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AdoptLegacyAnnotation opts a declaration into taking ownership of a matching imported GitOps record.
const AdoptLegacyAnnotation = Group + "/adopt-legacy"

type PolicyObservation struct {
	// UID identifies the PolicyService record independently of the Kubernetes declaration's UID.
	UID string `json:"uid,omitempty"`
}

type PolicySetSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              policyapi.PolicySetSpec `json:"forProvider"`
}

type PolicySetStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 PolicyObservation `json:"atProvider,omitempty"`
}

// PolicySet manages one PolicyService PolicySet named by metadata.name. The provider connects with its own
// service SVID and ignores spec.providerConfigRef.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="UID",type="string",JSONPath=".status.atProvider.uid"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,agentplane}
type PolicySet struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              PolicySetSpec   `json:"spec"`
	Status            PolicySetStatus `json:"status,omitempty"`
}

func (cr *PolicySet) PolicyObservation() *PolicyObservation { return &cr.Status.AtProvider }

// +kubebuilder:object:root=true
type PolicySetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PolicySet `json:"items"`
}
