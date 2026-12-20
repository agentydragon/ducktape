// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import (
	egressapi "github.com/agentydragon/ducktape/agentplane/egress/api/v1alpha1"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type EgressCredentialSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              egressapi.EgressCredentialSpec `json:"forProvider"`
}

type EgressCredentialStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 RecordObservation `json:"atProvider,omitempty"`
}

// EgressCredential declares a value-free definition through the Agentplane PolicyService.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="UID",type="string",JSONPath=".status.atProvider.uid"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,agentplane}
type EgressCredential struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              EgressCredentialSpec   `json:"spec"`
	Status            EgressCredentialStatus `json:"status,omitempty"`
}

func (cr *EgressCredential) RecordObservation() *RecordObservation { return &cr.Status.AtProvider }

// +kubebuilder:object:root=true
type EgressCredentialList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []EgressCredential `json:"items"`
}
