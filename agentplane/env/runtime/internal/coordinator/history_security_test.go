package coordinator

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	environmentruntimetransport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	environmentruntimetransporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"google.golang.org/protobuf/proto"
)

func TestHistoryIngressUsesRuntimeOwnedWorkloadAPISource(t *testing.T) {
	ca := environmentruntimetransporttesting.NewCA(t)
	identity, err := workloadid.ID{Namespace: "test", Name: "environment", CredentialID: "test-credential"}.URI()
	if err != nil {
		t.Fatal(err)
	}
	material := ca.Issue(t, identity)
	server := environmentruntimetransporttesting.NewWorkloadAPI(t, material, identity)
	config := environmentruntimetransport.Security{
		Mode: environmentruntimetransport.MutualTLS,
		TLS:  &environmentruntimetransport.Config{WorkloadAPISocket: server.Endpoint},
	}
	opened, err := config.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := opened.Close(); err != nil {
			t.Error(err)
		}
	})
	// History construction must reuse the source that Runtime opened for control TLS.
	runtime := &Runtime{security: opened}
	supervisor, err := runtime.ingressSupervisor(&envconfig.Endpoint{
		Target:     proto.String("history.test:8443"),
		Credential: &envconfig.Endpoint_Svid{Svid: &envconfig.SVIDEndpoint{ServerUri: proto.String(environmentruntimetransport.HistoryIngressURI), ProxyAddress: proto.String("127.0.0.1:18080")}},
	}, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	if supervisor == nil {
		t.Fatal("History ingress supervisor is nil")
	}
}
