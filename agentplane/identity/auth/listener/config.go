// Package listener configures the SPIFFE authentication for one listener.
package listener

import (
	"crypto/tls"

	"google.golang.org/grpc/credentials"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

const SPIFFE = "spiffe"

// The functions below take a settings block protovalidate has checked against listener.proto.

func TLSConfig(settings *listenerconfig.Listener, localURI string) (*tls.Config, error) {
	return serverTLSConfig(listenerFiles(settings), localURI, false, false)
}

// TLSConfigWithServices is the HTTP equivalent of ServerCredentialsWithServices.
// Missing certificates reach public health handlers; protected handlers require
// authentication, and every presented client certificate is verified.
func TLSConfigWithServices(settings *listenerconfig.Listener, localURI string) (*tls.Config, error) {
	return serverTLSConfig(listenerFiles(settings), localURI, true, true)
}

// ServerCredentials uses the listener's verified TLS identity for native RPCs.
// A missing certificate reaches public health methods; private methods still
// require an admitted client certificate. Every presented leaf is verified.
func ServerCredentials(settings *listenerconfig.Listener, localURI string) (credentials.TransportCredentials, error) {
	config, err := serverTLSConfig(listenerFiles(settings), localURI, true, false)
	if err != nil {
		return nil, err
	}
	return peertls.ServerCredentials(config)
}

// ServerCredentialsWithServices also verifies first-party service client certificates.
// Every protected method still needs its own exact service allowlist.
func ServerCredentialsWithServices(settings *listenerconfig.Listener, localURI string) (credentials.TransportCredentials, error) {
	config, err := serverTLSConfig(listenerFiles(settings), localURI, true, true)
	if err != nil {
		return nil, err
	}
	return peertls.ServerCredentials(config)
}

func listenerFiles(settings *listenerconfig.Listener) peertls.Config {
	return peertls.Config{
		CertFile: settings.GetTls().GetCertFile(), KeyFile: settings.GetTls().GetKeyFile(),
		CAFile: spiffeCAFile(settings),
	}
}

// spiffeCAFile reads spiffe or, until producers write it, the deprecated one-entry auth list; the schema refuses
// mixing them.
// CLEANUP(added 2026-12-17): read only spiffe once Listener.auth is reserved.
func spiffeCAFile(settings *listenerconfig.Listener) string {
	if spiffe := settings.GetSpiffe(); spiffe != nil {
		return spiffe.GetCaFile()
	}
	return settings.GetAuth()[0].GetCaFile()
}

func serverTLSConfig(files peertls.Config, localURI string, publicRPCs, serviceClients bool) (*tls.Config, error) {
	if serviceClients {
		return files.WorkloadServerTLSConfigWithServices(localURI, publicRPCs)
	}
	if publicRPCs {
		return files.WorkloadServerTLSConfigWithPublicHealth(localURI)
	}
	return files.WorkloadServerTLSConfig(localURI)
}
