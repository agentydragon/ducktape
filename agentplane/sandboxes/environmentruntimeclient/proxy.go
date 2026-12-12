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
