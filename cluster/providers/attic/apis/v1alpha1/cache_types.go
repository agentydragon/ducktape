package v1alpha1

import (
	"reflect"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
)

// CacheParameters are the Attic cache settings the provider manages. The cache
// name is the Crossplane external name, which defaults to the object name.
type CacheParameters struct {
	// IsPublic lets anonymous clients pull from the cache.
	// +kubebuilder:default=false
	IsPublic bool `json:"isPublic,omitempty"`

	// Priority orders substituters; a lower number wins. cache.nixos.org is 40.
	Priority int32 `json:"priority"`

	// StoreDir is the Nix store directory the cache serves, usually /nix/store.
	// It is fixed at creation: the provider reports drift as an error and
	// never rewrites it.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="storeDir is immutable"
	StoreDir string `json:"storeDir"`

	// UpstreamCacheKeyNames are signing-key names of upstream caches, such as
	// cache.nixos.org-1. Clients use them to skip uploading paths those caches
	// already serve.
	// +listType=set
	UpstreamCacheKeyNames []string `json:"upstreamCacheKeyNames"`

	// KeypairSecretRef selects a key in a Secret in this resource's namespace
	// that holds a `nix key generate-secret` string (<name>:<base64>). The
	// provider sends it only when it creates the cache, and never reads it
	// afterwards, so changing or removing it has no effect on an existing
	// cache. Without it the server generates a keypair.
	// +optional
	KeypairSecretRef *xpv2.LocalSecretKeySelector `json:"keypairSecretRef,omitempty"`
}

// CacheObservation records what the Attic server reports for the cache.
type CacheObservation struct {
	// PublicKey is the cache's signing public key in Nix's canonical format.
	PublicKey string `json:"publicKey,omitempty"`

	// SubstituterEndpoint is the URL clients put in `substituters`.
	SubstituterEndpoint string `json:"substituterEndpoint,omitempty"`

	// APIEndpoint is the URL Attic clients use for the cache's API.
	APIEndpoint string `json:"apiEndpoint,omitempty"`
}

// A CacheSpec defines the desired state of a Cache.
type CacheSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              CacheParameters `json:"forProvider"`
}

// A CacheStatus represents the observed state of a Cache.
type CacheStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 CacheObservation `json:"atProvider,omitempty"`
}

// A Cache manages an Attic binary cache. Deleting a cache on the server
// destroys its stored objects, so deleting this resource removes the remote
// cache only when its managementPolicies include Delete.
// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,attic}
type Cache struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   CacheSpec   `json:"spec"`
	Status CacheStatus `json:"status,omitempty"`
}

// CacheList contains a list of Cache.
// +kubebuilder:object:root=true
type CacheList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Cache `json:"items"`
}

// Cache type metadata.
var (
	CacheKind             = reflect.TypeOf(Cache{}).Name()
	CacheGroupVersionKind = SchemeGroupVersion.WithKind(CacheKind)
)
