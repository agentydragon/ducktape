package main

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// spiffeListener serves files' certificate and admits SVIDs issued under its CA.
func spiffeListener(address string, files peertls.Config) *listenerconfig.Listener {
	return &listenerconfig.Listener{
		ListenAddress: proto.String(address),
		Tls:           &listenerconfig.TLS{CertFile: proto.String(files.CertFile), KeyFile: proto.String(files.KeyFile)},
		Auth:          []*listenerconfig.Auth{{Mode: proto.String(listener.SPIFFE), CaFile: proto.String(files.CAFile)}},
	}
}

// dispatcherPeer is the Session Dispatcher at address, called with a Notification Service SVID issued by ca.
func dispatcherPeer(t *testing.T, ca *peertlstesting.CA, address string) *notificationconfig.SessionDispatcher {
	t.Helper()
	return &notificationconfig.SessionDispatcher{
		Target: proto.String(address), RequestTimeout: durationpb.New(5 * time.Second),
		Tls: peertlstesting.ClientTLSConfig(ca.IssueClientTLS(t, peertls.NotificationsURI, peertls.SessionDispatcherURI)),
	}
}
