package listener

import (
	"google.golang.org/grpc/credentials"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
)

// CLEANUP(added 2026-12-18): delete this file once MCP edge rpc_tls, Policy Controller grpc_tls and Sampler
// listen_tls are reserved; callers then use ServerCredentialsWithServices and GetListenAddress.

// ListenAddressOrLegacy reads settings when set, else the legacy peertls listener the schema allows instead.
func ListenAddressOrLegacy(settings *listenerconfig.Listener, legacy *peertlsconfig.ServerTLSListener) string {
	if settings != nil {
		return settings.GetListenAddress()
	}
	return legacy.GetListen()
}

// ServerCredentialsWithServicesOrLegacy serves settings when set, else the legacy peertls listener.
func ServerCredentialsWithServicesOrLegacy(
	settings *listenerconfig.Listener, legacy *peertlsconfig.ServerTLSListener, localURI string,
) (credentials.TransportCredentials, error) {
	if settings != nil {
		return ServerCredentialsWithServices(settings, localURI)
	}
	return peertls.ServerTLSListenerFromConfig(legacy).Credentials(localURI)
}
