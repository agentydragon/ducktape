// Package reference defines the names and metadata used to refer to an Environment.
package reference

const (
	EnvironmentGroup   = "agentplane.allegedly.works"
	EnvironmentVersion = "v1alpha1"

	// EnvironmentAPIVersion identifies the owner in existing workload registrations.
	EnvironmentAPIVersion = EnvironmentGroup + "/" + EnvironmentVersion

	// EnvironmentUIDLabel attaches a Kubernetes object to its Environment.
	EnvironmentUIDLabel = "agentplane.allegedly.works/environment-uid"
)
