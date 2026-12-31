// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import (
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +kubebuilder:validation:Pattern=`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`
// +kubebuilder:validation:XValidation:rule="self != '00000000-0000-0000-0000-000000000000'",message="UID must not be zero"
type VolumeRecordUID string

type VolumeParameters struct {
	// UID is the Environments Volume UID. Reapplying a declaration with the same UID observes the same retained Volume.
	UID         VolumeRecordUID `json:"uid"`
	PoolUID     VolumeRecordUID `json:"poolUid"`
	IdentityUID VolumeRecordUID `json:"identityUid"`
	// +kubebuilder:validation:Minimum=1
	CapacityBytes int64 `json:"capacityBytes"`
	// +kubebuilder:validation:Enum=Workspace;HarnessStore
	Purpose string `json:"purpose"`
	// +kubebuilder:validation:Enum=DirectoryTree;RawDiskImage;BlockFilesystem
	Layout string `json:"layout"`
}

type VolumeSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="Volume parameters are immutable"
	ForProvider VolumeParameters `json:"forProvider"`
}

type VolumeStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 RecordObservation `json:"atProvider,omitempty"`
}

// Volume declares a retained Environments Volume. Deleting the declaration leaves the Volume and its claim in place.
// The provider connects with its own service SVID and ignores spec.providerConfigRef.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="UID",type="string",JSONPath=".status.atProvider.uid"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,agentplane}
type Volume struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              VolumeSpec   `json:"spec"`
	Status            VolumeStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type VolumeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Volume `json:"items"`
}
