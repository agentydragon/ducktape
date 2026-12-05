package v1alpha1

import (
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Sandbox returns the Sandbox whose workload the record is for: the Sandbox name and UID labels the
// requester writes on a record with no owner reference. ok is false for any other record.
func (c *WorkloadCredential) Sandbox() (name string, uid types.UID, ok bool) {
	// CLEANUP(added 2026-12-05): Remove this branch once no WorkloadCredential has a Sandbox owner
	// reference (`kubectl get workloadcredentials -A -o json` lists none); the requester relabels each one it reads.
	if controller := metav1.GetControllerOfNoCopy(c); controller != nil {
		if controller.APIVersion != sandboxapi.GroupVersion.String() || controller.Kind != sandboxapi.SandboxKind {
			return "", "", false
		}
		return controller.Name, controller.UID, true
	}
	name, uid = c.Labels[sandboxapi.SandboxLabel], types.UID(c.Labels[sandboxapi.SandboxUIDLabel])
	return name, uid, len(c.OwnerReferences) == 0 && name != "" && uid != ""
}
