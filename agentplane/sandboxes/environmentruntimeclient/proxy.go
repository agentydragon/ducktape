package environmentruntimeclient

import (
	"fmt"
)

const (
	// EnvironmentUIDMetadataKey names the environment a call through the Environments proxy is for.
	EnvironmentUIDMetadataKey = "x-agentplane-environment-uid"
	IncarnationUIDMetadataKey = "x-agentplane-incarnation-uid"

	proxyServicePort = 8082
	proxyService     = "environments"
)

// TargetTemplate routes each environment's Environment Runtime RPCs through the stable Environments Service of
// `{namespace}`.
func TargetTemplate() string {
	return fmt.Sprintf("%s.{namespace}.svc:%d", proxyService, proxyServicePort)
}
