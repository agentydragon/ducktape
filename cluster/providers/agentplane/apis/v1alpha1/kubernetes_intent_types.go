// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import (
	egressapi "github.com/agentydragon/ducktape/agentplane/egress/api/v1alpha1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type ManagedServiceAccountSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              policyapi.ManagedServiceAccountSpec `json:"forProvider"`
}

type ManagedServiceAccountStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 RecordObservation `json:"atProvider,omitempty"`
}

// ManagedServiceAccount submits one PostgreSQL intent record through the Agentplane PolicyService.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="UID",type="string",JSONPath=".status.atProvider.uid"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,agentplane}
type ManagedServiceAccount struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ManagedServiceAccountSpec   `json:"spec"`
	Status            ManagedServiceAccountStatus `json:"status,omitempty"`
}

func (cr *ManagedServiceAccount) RecordObservation() *RecordObservation { return &cr.Status.AtProvider }

// +kubebuilder:object:root=true
type ManagedServiceAccountList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ManagedServiceAccount `json:"items"`
}

type ServiceAccountGrantSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              ServiceAccountGrantParameters         `json:"forProvider"`
	ReferencePolicies        *ServiceAccountGrantReferencePolicies `json:"referencePolicies,omitempty"`
}

type ServiceAccountGrantParameters struct {
	ServiceAccount policyapi.ServiceAccountTarget `json:"serviceAccount"`
	// RoleSets names KubernetesRoleSets in this grant's namespace. Grants on one ServiceAccount combine additively.
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	// +required
	RoleSets []string `json:"roleSets,omitempty"`
	// The Policy Controller deletes the grant at this instant. Do not set it on a GitOps-owned grant,
	// which GitOps would recreate.
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`
	// RoleSetUIDs pins the referenced KubernetesRoleSet records.
	RoleSetUIDs map[string]string        `json:"roleSetUids,omitempty"`
	RoleSetRefs []policyapi.SetReference `json:"roleSetRefs,omitempty"`
}

type ServiceAccountGrantStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 RecordObservation `json:"atProvider,omitempty"`
}

// ServiceAccountGrant submits one PostgreSQL intent record through the Agentplane PolicyService.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="UID",type="string",JSONPath=".status.atProvider.uid"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,agentplane}
type ServiceAccountGrant struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ServiceAccountGrantSpec   `json:"spec"`
	Status            ServiceAccountGrantStatus `json:"status,omitempty"`
}

func (cr *ServiceAccountGrant) RecordObservation() *RecordObservation { return &cr.Status.AtProvider }

// +kubebuilder:object:root=true
type ServiceAccountGrantList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ServiceAccountGrant `json:"items"`
}

type KubernetesRoleSetSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              policyapi.KubernetesRoleSetSpec `json:"forProvider"`
}

type KubernetesRoleSetStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 RecordObservation `json:"atProvider,omitempty"`
}

// KubernetesRoleSet submits one PostgreSQL intent record through the Agentplane PolicyService.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="UID",type="string",JSONPath=".status.atProvider.uid"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,agentplane}
type KubernetesRoleSet struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              KubernetesRoleSetSpec   `json:"spec"`
	Status            KubernetesRoleSetStatus `json:"status,omitempty"`
}

func (cr *KubernetesRoleSet) RecordObservation() *RecordObservation { return &cr.Status.AtProvider }

// +kubebuilder:object:root=true
type KubernetesRoleSetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []KubernetesRoleSet `json:"items"`
}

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
