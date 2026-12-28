// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import (
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type KubernetesStoragePool struct {
	// +kubebuilder:validation:MinLength=1
	Cluster string `json:"cluster"`
	// +kubebuilder:validation:MinLength=1
	StorageClass string `json:"storageClass"`
}

type StoragePoolParameters struct {
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="pool placement is immutable"
	Kubernetes KubernetesStoragePool `json:"kubernetes"`
	// +kubebuilder:validation:Minimum=0
	CeilingBytes *int64 `json:"ceilingBytes,omitempty"`
}

type StoragePoolSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              StoragePoolParameters `json:"forProvider"`
}

type StoragePoolStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 RecordObservation `json:"atProvider,omitempty"`
}

// StoragePool manages one Environments storage pool named by metadata.name. The provider connects with its own
// service SVID and ignores spec.providerConfigRef.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="UID",type="string",JSONPath=".status.atProvider.uid"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,agentplane}
type StoragePool struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              StoragePoolSpec   `json:"spec"`
	Status            StoragePoolStatus `json:"status,omitempty"`
}

func (cr *StoragePool) RecordObservation() *RecordObservation { return &cr.Status.AtProvider }

// +kubebuilder:object:root=true
type StoragePoolList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []StoragePool `json:"items"`
}
