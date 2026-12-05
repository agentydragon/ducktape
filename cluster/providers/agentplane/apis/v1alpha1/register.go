// Adapted from Crossplane provider-template; see LICENSE-APACHE-2.0.

package v1alpha1

import (
	"reflect"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

// Package type metadata.
const (
	Group   = "agentplane.m.allegedly.works"
	Version = "v1alpha1"
)

var (
	// SchemeGroupVersion is group version used to register these objects.
	SchemeGroupVersion = schema.GroupVersion{Group: Group, Version: Version}

	// SchemeBuilder is used to add go types to the GroupVersionKind scheme.
	SchemeBuilder = &scheme.Builder{GroupVersion: SchemeGroupVersion}
)

// Managed kind metadata.
var (
	StandingWorkloadRegistrationGroupVersionKind = SchemeGroupVersion.WithKind("StandingWorkloadRegistration")
	EnvironmentTemplateGroupVersionKind          = SchemeGroupVersion.WithKind("EnvironmentTemplate")
	EgressCredentialGroupVersionKind             = SchemeGroupVersion.WithKind("EgressCredential")
	ManagedServiceAccountGroupVersionKind        = SchemeGroupVersion.WithKind("ManagedServiceAccount")
	ServiceAccountGrantGroupVersionKind          = SchemeGroupVersion.WithKind("ServiceAccountGrant")
	KubernetesRoleSetGroupVersionKind            = SchemeGroupVersion.WithKind("KubernetesRoleSet")
	IdentityKind                                 = reflect.TypeOf(Identity{}).Name()
	IdentityGroupVersionKind                     = SchemeGroupVersion.WithKind(IdentityKind)
	PolicyBindingGroupVersionKind                = SchemeGroupVersion.WithKind("PolicyBinding")
	PolicySetGroupVersionKind                    = SchemeGroupVersion.WithKind("PolicySet")
)
