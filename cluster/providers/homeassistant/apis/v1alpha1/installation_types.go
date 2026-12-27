package v1alpha1

import (
	"reflect"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
)

// InstallationParameters configures one installation and its token consumers.
type InstallationParameters struct {
	// +kubebuilder:validation:MinLength=1
	OwnerUsername string `json:"ownerUsername"`
	// OwnerDisplayName applies only when creating the first user.
	// +kubebuilder:validation:MinLength=1
	OwnerDisplayName string `json:"ownerDisplayName"`
	// +kubebuilder:validation:MinLength=1
	TimeZone string `json:"timeZone"`
	// LocationSecret is an optional same-namespace Secret with latitude and longitude.
	LocationSecret string        `json:"locationSecret,omitempty"`
	HTTP           *HTTPSettings `json:"http,omitempty"`
	// +listType=map
	// +listMapKey=clientName
	Tokens []AccessToken `json:"tokens,omitempty"`
}

// HTTPSettings describes the listener behind the gateway. TLS defaults belong to HA.
type HTTPSettings struct {
	// +kubebuilder:validation:MinItems=1
	ServerHost []string `json:"serverHost"`
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	ServerPort             int32    `json:"serverPort"`
	TrustedProxies         []string `json:"trustedProxies"`
	CorsAllowedOrigins     []string `json:"corsAllowedOrigins"`
	LoginAttemptsThreshold int32    `json:"loginAttemptsThreshold"`
	IPBanEnabled           bool     `json:"ipBanEnabled"`
	UseXFrameOptions       bool     `json:"useXFrameOptions"`
	UseXForwardedFor       bool     `json:"useXForwardedFor"`
}

type AccessToken struct {
	// +kubebuilder:validation:MinLength=1
	ClientName string `json:"clientName"`
	// SecretName stores the token in key "token" in the installation namespace.
	// +kubebuilder:validation:MinLength=1
	SecretName string `json:"secretName"`
	// ReadOnlyUser selects a local-only read-only account. Omit for owner tokens.
	ReadOnlyUser string `json:"readOnlyUser,omitempty"`
}

type InstallationObservation struct {
	OwnerID      string   `json:"ownerID,omitempty"`
	PendingSteps []string `json:"pendingSteps,omitempty"`
	Drift        []string `json:"drift,omitempty"`
}

// An InstallationSpec defines the desired state of an Installation.
type InstallationSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              InstallationParameters `json:"forProvider"`
}

// An InstallationStatus represents the observed state of an Installation.
type InstallationStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 InstallationObservation `json:"atProvider,omitempty"`
}

// Installation manages one Home Assistant server. Removal always orphans the installation.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,homeassistant}
type Installation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   InstallationSpec   `json:"spec"`
	Status InstallationStatus `json:"status,omitempty"`
}

// InstallationList contains a list of Installation.
// +kubebuilder:object:root=true
type InstallationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Installation `json:"items"`
}

// Installation type metadata.
var (
	InstallationKind             = reflect.TypeOf(Installation{}).Name()
	InstallationGroupVersionKind = SchemeGroupVersion.WithKind(InstallationKind)
)
