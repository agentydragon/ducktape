package main

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/background/backgroundconfig"

	"github.com/agentydragon/ducktape/agentplane/github_observer/observerconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// spiffeListener serves files' certificate and admits SVIDs issued under its CA.
func spiffeListener(address string, files peertls.Config) *listenerconfig.Listener {
	return &listenerconfig.Listener{
		ListenAddress: proto.String(address),
		Tls:           &listenerconfig.TLS{CertFile: proto.String(files.CertFile), KeyFile: proto.String(files.KeyFile)},
		Spiffe:        &listenerconfig.SpiffeAuth{CaFile: proto.String(files.CAFile)},
	}
}

// dispatcherPeer is the Session Dispatcher at address, called with a GitHub Observer SVID issued by ca.
func dispatcherPeer(t *testing.T, ca *peertlstesting.CA, address string) *observerconfig.SessionDispatcher {
	t.Helper()
	return &observerconfig.SessionDispatcher{
		Target: proto.String(address), RequestTimeout: durationpb.New(5 * time.Second),
		Tls: peertlstesting.ClientTLSConfig(ca.IssueClientTLS(t, peertls.GitHubObserverURI, peertls.SessionDispatcherURI)),
	}
}

func testRedeliveryWindow() *durationpb.Duration { return durationpb.New(time.Hour) }

func runnerSettings() *backgroundconfig.Runner {
	return &backgroundconfig.Runner{
		Lease: durationpb.New(time.Minute), LockTimeout: durationpb.New(time.Second),
		BatchDelay: durationpb.New(0), PassDelay: durationpb.New(0), Poll: durationpb.New(time.Second), MaxRetainedWalBytes: proto.Int64(1 << 30), StatusInterval: durationpb.New(time.Second),
	}
}
