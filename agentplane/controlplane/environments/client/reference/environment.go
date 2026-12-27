// Package reference defines the names and metadata used to refer to an Environment.
package reference

const (
	SandboxKind        = "Sandbox"
	EnvironmentGroup   = "agentplane.allegedly.works"
	EnvironmentVersion = "v1alpha1"

	// EnvironmentAPIVersion identifies the owner in existing workload registrations and launcher grants.
	EnvironmentAPIVersion = EnvironmentGroup + "/" + EnvironmentVersion

	// SandboxLabel and SandboxUIDLabel attach a Kubernetes object to its Environment.
	SandboxLabel    = "agentplane.allegedly.works/sandbox"
	SandboxUIDLabel = "agentplane.allegedly.works/sandbox-uid"
)
