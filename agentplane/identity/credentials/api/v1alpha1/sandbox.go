package v1alpha1

import (
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"k8s.io/apimachinery/pkg/types"
)

// Sandbox returns the Sandbox whose workload the record is for: the Sandbox name and UID labels the
// requester writes on the record. ok is false for any other record.
func (c *WorkloadCredential) Sandbox() (name string, uid types.UID, ok bool) {
	name, uid = c.Labels[sandboxapi.SandboxLabel], types.UID(c.Labels[sandboxapi.SandboxUIDLabel])
	return name, uid, name != "" && uid != ""
}
