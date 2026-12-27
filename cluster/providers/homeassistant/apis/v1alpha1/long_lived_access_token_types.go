package v1alpha1

import (
	"reflect"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
)

// LongLivedAccessTokenParameters selects exactly one token holder.
// +kubebuilder:validation:XValidation:rule="(has(self.owner) && self.owner) != has(self.userRef)",message="select owner or userRef"
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="token identity and destination are immutable"
type LongLivedAccessTokenParameters struct {
	// +kubebuilder:validation:MinLength=1
	ClientName string `json:"clientName"`
	// SecretName stores the token in key "token" in this namespace.
	// +kubebuilder:validation:MinLength=1
	SecretName string `json:"secretName"`
	Owner      bool   `json:"owner,omitempty"`
	// UserRef selects a User in this namespace with the same provider config.
	UserRef *UserReference `json:"userRef,omitempty"`
}

type UserReference struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

type LongLivedAccessTokenObservation struct {
	UserID string `json:"userID,omitempty"`
}

// A LongLivedAccessTokenSpec defines the desired state of a LongLivedAccessToken.
type LongLivedAccessTokenSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              LongLivedAccessTokenParameters `json:"forProvider"`
}

// A LongLivedAccessTokenStatus represents the observed state of a LongLivedAccessToken.
type LongLivedAccessTokenStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 LongLivedAccessTokenObservation `json:"atProvider,omitempty"`
}

// LongLivedAccessToken manages a single client token and its Secret.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,homeassistant}
type LongLivedAccessToken struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   LongLivedAccessTokenSpec   `json:"spec"`
	Status LongLivedAccessTokenStatus `json:"status,omitempty"`
}

// LongLivedAccessTokenList contains a list of LongLivedAccessToken.
// +kubebuilder:object:root=true
type LongLivedAccessTokenList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []LongLivedAccessToken `json:"items"`
}

// LongLivedAccessToken type metadata.
var (
	LongLivedAccessTokenKind             = reflect.TypeOf(LongLivedAccessToken{}).Name()
	LongLivedAccessTokenGroupVersionKind = SchemeGroupVersion.WithKind(LongLivedAccessTokenKind)
)
