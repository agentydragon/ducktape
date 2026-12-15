package environmentruntimeclient

import "fmt"

const (
	// EnvironmentUIDMetadataKey names the environment a call is for by its UID.
	EnvironmentUIDMetadataKey = "x-agentplane-environment-uid"
	// CLEANUP(added 2026-12-15): Remove the five Sandbox*MetadataKey headers once #24899 lands; it may land only
	//   after every caller of the Environments proxy runs an image that sends EnvironmentUIDMetadataKey.
	SandboxMetadataKey               = "x-agentplane-sandbox"
	SandboxNamespaceMetadataKey      = "x-agentplane-sandbox-namespace"
	SandboxUIDMetadataKey            = "x-agentplane-sandbox-uid"
	SandboxOwnerNamespaceMetadataKey = "x-agentplane-sandbox-owner-namespace"
	SandboxOwnerNameMetadataKey      = "x-agentplane-sandbox-owner-name"
	IncarnationUIDMetadataKey        = "x-agentplane-incarnation-uid"

	proxyServicePort = 8082
	proxyService     = "environments"
)

// TargetTemplate routes each Sandbox's Environment Runtime RPCs through the stable Environments Service.
func TargetTemplate() string {
	return fmt.Sprintf("%s.{namespace}.svc:%d", proxyService, proxyServicePort)
}

// SandboxMetadataPairs identifies the environment at the Environments proxy by UID, and by the legacy Sandbox
// headers that proxies older than EnvironmentUIDMetadataKey route on. Calls bound to a specific Runtime also supply
// IncarnationUIDMetadataKey.
// CLEANUP(added 2026-12-15): Send only EnvironmentUIDMetadataKey once #24899 lands.
func SandboxMetadataPairs(namespace, name, uid string) []string {
	return []string{
		EnvironmentUIDMetadataKey, uid,
		SandboxMetadataKey, name,
		SandboxNamespaceMetadataKey, namespace,
		SandboxUIDMetadataKey, uid,
		SandboxOwnerNamespaceMetadataKey, namespace,
		SandboxOwnerNameMetadataKey, name,
	}
}
