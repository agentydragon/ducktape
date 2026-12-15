package v1alpha1

import (
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type StandingWorkloadRegistrationParameters struct {
	// IdentityName selects the Identity whose UID the provider resolves and pins. Replacing the
	// declared subject requires deleting this declaration, which revokes the old registration.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="replace this declaration to change the subject"
	IdentityName string `json:"identityName"`
	// IdentityUID optionally pins the Identity record incarnation. When omitted, the provider resolves
	// IdentityName according to spec.referencePolicies.identity.resolve.
	IdentityUID string `json:"identityUid,omitempty"`
}

type StandingWorkloadRegistrationSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              StandingWorkloadRegistrationParameters         `json:"forProvider"`
	ReferencePolicies        *StandingWorkloadRegistrationReferencePolicies `json:"referencePolicies,omitempty"`
}

type StandingWorkloadRegistrationStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 RecordObservation `json:"atProvider,omitempty"`
}

// StandingWorkloadRegistration declares an ownerless workload registration in its own namespace.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,agentplane}
type StandingWorkloadRegistration struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              StandingWorkloadRegistrationSpec   `json:"spec"`
	Status            StandingWorkloadRegistrationStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type StandingWorkloadRegistrationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []StandingWorkloadRegistration `json:"items"`
}
