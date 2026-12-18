package environmentruntimeclient

import (
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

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
// The optional projected UID adds one live canary to the startup allowlist.
func SelectProxy(uid string, gatewayDefault bool, configured []string, address string, tls *peertls.ClientTLS) (string, *peertls.ClientTLS, error) {
	return selectProxy(uid, gatewayDefault, configured, address, tls, "/etc/agentplane-runtime-canary/environment-uid")
}

func selectProxy(uid string, gatewayDefault bool, configured []string, address string, tls *peertls.ClientTLS, path string) (string, *peertls.ClientTLS, error) {
	if uid == "" {
		if gatewayDefault {
			return "", nil, fmt.Errorf("Runtime gateway requires an Environment UID")
		}
		return address, tls, nil
	}
	if !gatewayDefault && !slices.Contains(configured, uid) {
		data, err := os.ReadFile(path)
		if err != nil || strings.TrimSpace(string(data)) != uid {
			return address, tls, nil
		}
	}
	if tls == nil {
		return "", nil, fmt.Errorf("Runtime gateway requires client TLS")
	}
	pinned := *tls
	pinned.ServerURI = peertls.RuntimeProxyURI
	if !gatewayDefault {
		slog.Info("Selected standalone Runtime gateway")
	}
	return "runtime-gateway:8082", &pinned, nil
}
