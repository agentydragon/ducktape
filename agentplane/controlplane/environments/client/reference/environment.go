// Package reference defines the names and metadata used to refer to an Environment.
package reference

const (
	EnvironmentGroup   = "agentplane.allegedly.works"
	EnvironmentVersion = "v1alpha1"

	// EnvironmentAPIVersion identifies the owner in existing workload registrations.
	EnvironmentAPIVersion = EnvironmentGroup + "/" + EnvironmentVersion

	// EnvironmentLabel and EnvironmentUIDLabel attach a Kubernetes object to its Environment.
	EnvironmentNameLabel     = "agentplane.allegedly.works/environment"
	EnvironmentOwnerUIDLabel = "agentplane.allegedly.works/environment-uid"

	// Existing cache selectors must keep finding children created before the label migration.
	EnvironmentLabel    = "agentplane.allegedly.works/sandbox"
	EnvironmentUIDLabel = "agentplane.allegedly.works/sandbox-uid"
)
