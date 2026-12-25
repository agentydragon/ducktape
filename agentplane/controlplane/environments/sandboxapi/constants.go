package sandboxapi

const (
	// CreateIntentAnnotation is the receipt a Sandbox's creator writes with it, so that its retry of the same create
	// adopts the Sandbox where another create of the name is refused. Each creator compares it only with its own
	// receipts.
	CreateIntentAnnotation = "agentplane.allegedly.works/create-intent"

	ConditionRunning                     = "Running"
	ConditionWorkloadReady               = "WorkloadReady"
	ConditionEnvironmentRuntimeConnected = "EnvironmentRuntimeConnected"
	ConditionBootstrapped                = "Bootstrapped"
	ConditionReady                       = "Ready"
	ConditionQuiesced                    = "Quiesced"

	// EnvironmentRuntimeServicePort is the Environment Runtime's mTLS listener port in a Pod or KubeVirt guest.
	EnvironmentRuntimeServicePort           = 9090
	EnvironmentRuntimeCredentialMetadataKey = "agentplane.allegedly.works/environment-runtime-credential"
)
