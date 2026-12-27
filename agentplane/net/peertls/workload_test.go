package peertls_test

import (
	"context"
	"crypto/x509"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	environmentruntimetransporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
)

func TestOpenedSecurityUsesWorkloadAPIStreamForHandshakeAndPinsIdentity(t *testing.T) {
	ca := environmentruntimetransporttesting.NewCA(t)
	runnerURI := workloadURI(t, "workload-credential")
	initial := ca.Issue(t, runnerURI)
	rotated := ca.Issue(t, runnerURI)
	otherURI := workloadURI(t, "other-credential")
	changedIdentity := ca.Issue(t, otherURI)
	workloadServer := environmentruntimetransporttesting.NewWorkloadAPI(t, initial, runnerURI)
	security := peertls.Security{
		Mode: peertls.MutualTLS,
		TLS:  &peertls.Config{WorkloadAPISocket: workloadServer.Endpoint},
	}
	opened, err := security.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := opened.Close(); err != nil {
			t.Errorf("close opened security: %v", err)
		}
	}()
	if got, err := opened.LocalIdentity(x509.ExtKeyUsageServerAuth); err != nil || got != runnerURI {
		t.Fatalf("LocalIdentity() = %q, %v; want %q", got, err, runnerURI)
	}

	gateway := ca.Issue(t, peertls.RuntimeProxyURI)
	clientCredentials, err := gateway.ClientCredentials(runnerURI)
	if err != nil {
		t.Fatal(err)
	}
	serverCredentials, err := opened.ServerCredentials(peertls.RuntimeProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	initialInfo, _, err := handshake(t, clientCredentials, serverCredentials)
	if err != nil {
		t.Fatal(err)
	}
	if got := peerLeaf(t, initialInfo); string(got.Raw) != string(environmentruntimetransporttesting.ReadCertificateDER(t, initial.CertFile)) {
		t.Fatal("initial Workload API handshake did not present the initial SVID")
	}

	rotationDone := make(chan struct{})
	go func() {
		defer close(rotationDone)
		for range 64 {
			select {
			case workloadServer.Updates <- workloadServer.SVID(t, rotated, runnerURI):
			case <-t.Context().Done():
				return
			}
		}
	}()
	// Handshakes read bundles while the source replaces them. This target runs
	// with the race detector to cover the upstream X509Source rotation boundary.
	for range 32 {
		if _, _, err := handshake(t, clientCredentials, serverCredentials); err != nil {
			t.Fatalf("concurrent Workload API rotation: %v", err)
		}
	}
	<-rotationDone
	rotatedDER := environmentruntimetransporttesting.ReadCertificateDER(t, rotated.CertFile)
	eventually.Within(t, 5*time.Second, func() (bool, string) {
		clientInfo, _, err := handshake(t, clientCredentials, serverCredentials)
		if err != nil {
			t.Fatalf("handshake during SVID rotation: %v", err)
		}
		return string(peerLeaf(t, clientInfo).Raw) == string(rotatedDER), "Workload API source did not rotate the presented certificate"
	})

	workloadServer.Updates <- workloadServer.SVID(t, changedIdentity, otherURI)
	eventually.Within(t, 5*time.Second, func() (bool, string) {
		_, _, err := handshake(t, clientCredentials, serverCredentials)
		return err != nil && strings.Contains(err.Error(), "identity changed"),
			fmt.Sprintf("identity switch was not rejected, last handshake error: %v", err)
	})

	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}
	workloadServer.WaitForStreamsToClose(t)
}

func TestWorkloadAPIConfigurationRequiresOneCanonicalUnixSocket(t *testing.T) {
	for name, config := range map[string]peertls.Config{
		"valid URI":           {WorkloadAPISocket: "unix:///run/agentplane/workload.sock"},
		"missing URI slashes": {WorkloadAPISocket: "unix:/run/agentplane/workload.sock"},
		"relative URI path":   {WorkloadAPISocket: "unix://relative/workload.sock"},
		"non-Unix URI":        {WorkloadAPISocket: "tcp:///run/agentplane/workload.sock"},
		"empty query":         {WorkloadAPISocket: "unix:///run/agentplane/workload.sock?"},
		"empty fragment":      {WorkloadAPISocket: "unix:///run/agentplane/workload.sock#"},
		"mixed file and workload sources": {
			CertFile: "/run/tls.crt", KeyFile: "/run/tls.key", CAFile: "/run/ca.crt",
			WorkloadAPISocket: "unix:///run/agentplane/workload.sock",
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := config.Validate()
			if name == "valid URI" {
				if err != nil {
					t.Fatalf("Validate() rejected valid socket: %v", err)
				}
			} else if err == nil {
				t.Fatalf("Validate() accepted invalid config: %+v", config)
			}
		})
	}
	config := peertls.Security{
		Mode: peertls.MutualTLS,
		TLS:  &peertls.Config{WorkloadAPISocket: "unix:///run/agentplane/workload.sock"},
	}
	if _, err := config.TLS.ServerCredentials(peertls.RuntimeProxyURI); err == nil || !strings.Contains(err.Error(), "Security.Open(ctx)") {
		t.Fatalf("file-only Config.ServerCredentials() error = %v, want explicit Open(ctx) error", err)
	}
}
