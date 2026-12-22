package v1alpha1

import (
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/reference"
	"k8s.io/apimachinery/pkg/types"
)

// Sandbox returns the Sandbox whose workload the record is for: the Sandbox name and UID labels the
// requester writes on the record. ok is false for any other record.
func (c *WorkloadCredential) Sandbox() (name string, uid types.UID, ok bool) {
	name, uid = c.Labels[reference.SandboxLabel], types.UID(c.Labels[reference.SandboxUIDLabel])
	return name, uid, name != "" && uid != ""
}
