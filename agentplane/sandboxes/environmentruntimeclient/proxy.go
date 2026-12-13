package environmentruntimeclient

import "fmt"

const (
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

// SandboxMetadataPairs identifies the Sandbox and its owner at the Environments
// proxy. Calls bound to a specific Runtime also supply IncarnationUIDMetadataKey.
func SandboxMetadataPairs(namespace, name, uid string) []string {
	return []string{
		SandboxMetadataKey, name,
		SandboxNamespaceMetadataKey, namespace,
		SandboxUIDMetadataKey, uid,
		SandboxOwnerNamespaceMetadataKey, namespace,
		SandboxOwnerNameMetadataKey, name,
	}
}
