// Package reference defines the names and metadata used to refer to an Environment.
package reference

const (
	RetiredSandboxKind = "Sandbox"
	EnvironmentGroup   = "agentplane.allegedly.works"
	EnvironmentVersion = "v1alpha1"

	// EnvironmentAPIVersion identifies the owner in existing workload registrations.
	EnvironmentAPIVersion = EnvironmentGroup + "/" + EnvironmentVersion

	// EnvironmentLabel and EnvironmentUIDLabel attach a Kubernetes object to its Environment.
	EnvironmentLabel    = "agentplane.allegedly.works/sandbox"
	EnvironmentUIDLabel = "agentplane.allegedly.works/sandbox-uid"
)
