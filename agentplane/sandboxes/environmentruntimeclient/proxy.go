package environmentruntimeclient

import (
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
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

// SelectProxy chooses a transport once per HarnessHost call or Executor session.
func SelectProxy(uid string, gatewayDefault bool, address string, tls *peertls.ClientTLS) (string, *peertls.ClientTLS, error) {
	if !gatewayDefault {
		return address, tls, nil
	}
	if uid == "" {
		return "", nil, fmt.Errorf("Runtime gateway requires an Environment UID")
	}
	if tls == nil {
		return "", nil, fmt.Errorf("Runtime gateway requires client TLS")
	}
	pinned := *tls
	pinned.ServerURI = peertls.RuntimeProxyURI
	return "runtime-gateway:8082", &pinned, nil
}
