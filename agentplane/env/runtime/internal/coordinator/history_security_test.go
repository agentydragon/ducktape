package coordinator

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/firecracker/workloadidentity"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	environmentruntimetransport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	environmentruntimetransporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/spiffe/go-spiffe/v2/proto/spiffe/workload"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

func TestHistoryIngressUsesRuntimeOwnedWorkloadAPISource(t *testing.T) {
	ca := environmentruntimetransporttesting.NewCA(t)
	identity, err := workloadid.ID{Namespace: "test", Name: "sandbox", CredentialID: "test-credential"}.URI()
	if err != nil {
		t.Fatal(err)
	}
	material := ca.Issue(t, identity)
	read := func(path string) []byte {
		value, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	response, err := workloadidentity.ParsePEM(read(material.CertFile), read(material.KeyFile), read(material.CAFile))
	if err != nil {
		t.Fatal(err)
	}
	source := workloadidentity.New()
	if err := source.Set(response); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "workload.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	workload.RegisterSpiffeWorkloadAPIServer(server, source)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	config := environmentruntimetransport.Security{
		Mode: environmentruntimetransport.MutualTLS,
		TLS:  &environmentruntimetransport.Config{WorkloadAPISocket: "unix://" + socket},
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
