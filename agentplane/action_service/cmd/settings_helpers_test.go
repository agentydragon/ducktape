package main

import (
	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
)

// testConfig is a configuration with test limits and no Action groups.
func testConfig() config {
	return config{settings: &actionconfig.Settings{
		BackgroundMigrations: settingstest.BackgroundMigrations(),
		DatabasePool:         settingstest.DatabasePool(),
		WorkerTiming:         settingstest.WorkerTiming(),
		McpExecutorTiming:    settingstest.MCPExecutorTiming(),
		PushTiming:           settingstest.PushTiming(),
	}, actionGroups: &catalog.Catalog{}}
}

// policyServiceSettings is the settings block naming a test PolicyService.
func policyServiceSettings(peer identitycache.Peer) *peertlsconfig.PolicyServicePeer {
	tls := peer.TLS
	return &peertlsconfig.PolicyServicePeer{
		Target: new(peer.Target),
		Tls: &peertlsconfig.ClientTLS{
			CaFile: new(tls.CAFile), ServerUri: new(tls.ServerURI),
			CertFile: new(tls.CertFile), KeyFile: new(tls.KeyFile), ClientUri: new(tls.ClientURI),
		},
	}
}

// spiffeListener serves certFile/keyFile on address and admits SVIDs issued under caFile.
func spiffeListener(address, certFile, keyFile, caFile string) *listenerconfig.Listener {
	return &listenerconfig.Listener{
		ListenAddress: new(address),
		Tls:           &listenerconfig.TLS{CertFile: new(certFile), KeyFile: new(keyFile)},
		Spiffe:        &listenerconfig.SpiffeAuth{CaFile: new(caFile)},
	}
}
