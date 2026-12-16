package main

import (
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"google.golang.org/protobuf/proto"
)

// policyServiceSettings is the settings block naming a test PolicyService.
func policyServiceSettings(peer identitycache.Peer) *peertlsconfig.PolicyServicePeer {
	tls := peer.TLS
	return &peertlsconfig.PolicyServicePeer{
		Target: proto.String(peer.Target),
		Tls: &peertlsconfig.ClientTLS{
			CaFile: proto.String(tls.CAFile), ServerUri: proto.String(tls.ServerURI),
			CertFile: proto.String(tls.CertFile), KeyFile: proto.String(tls.KeyFile), ClientUri: proto.String(tls.ClientURI),
		},
	}
}

// spiffeListener serves files' certificate and admits SVIDs issued under its CA.
func spiffeListener(address string, files peertls.Config) *listenerconfig.Listener {
	return &listenerconfig.Listener{
		ListenAddress: proto.String(address),
		Tls:           &listenerconfig.TLS{CertFile: proto.String(files.CertFile), KeyFile: proto.String(files.KeyFile)},
		Auth:          []*listenerconfig.Auth{{Mode: proto.String(listener.SPIFFE), CaFile: proto.String(files.CAFile)}},
	}
}

// bearerPeers are outbound peers authenticating with token files.
func bearerPeers(actionsURL, actionsToken, dispatcherTarget, dispatcherToken string) (*notificationconfig.Actions, *notificationconfig.SessionDispatcher) {
	return &notificationconfig.Actions{
		Url: proto.String(actionsURL), TokenFile: proto.String(actionsToken), RequestTimeoutS: proto.Float64(5),
	}, &notificationconfig.SessionDispatcher{
		Target: proto.String(dispatcherTarget), TokenFile: proto.String(dispatcherToken), RequestTimeoutS: proto.Float64(5),
	}
}
