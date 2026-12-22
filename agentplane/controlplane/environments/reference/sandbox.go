// Package reference defines the names and metadata used to refer to an Environment.
package reference

const (
	SandboxKind    = "Sandbox"
	SandboxGroup   = "agentplane.allegedly.works"
	SandboxVersion = "v1alpha1"

	// SandboxAPIVersion identifies the owner in existing workload registrations and launcher grants.
	SandboxAPIVersion = SandboxGroup + "/" + SandboxVersion

	// SandboxLabel and SandboxUIDLabel attach a Kubernetes object to its Environment.
	SandboxLabel    = "agentplane.allegedly.works/sandbox"
	SandboxUIDLabel = "agentplane.allegedly.works/sandbox-uid"
)
