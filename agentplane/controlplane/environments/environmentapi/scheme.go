package environmentapi

import (
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	GroupVersion  = schema.GroupVersion{Group: reference.EnvironmentGroup, Version: reference.EnvironmentVersion}
	schemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)
	AddToScheme   = schemeBuilder.AddToScheme
)

// addKnownTypes registers Environment under the Kind "Sandbox", not its Go type name: owner references on live
// workloads and stored records carry that Kind.
func addKnownTypes(scheme *runtime.Scheme) error {
	scheme.AddKnownTypeWithName(GroupVersion.WithKind(reference.SandboxKind), &Environment{})
	scheme.AddKnownTypeWithName(GroupVersion.WithKind(reference.SandboxKind+"List"), &EnvironmentList{})
	metav1.AddToGroupVersion(scheme, GroupVersion)
	return nil
}
