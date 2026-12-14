package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestWorkloadReaderRollReconnectsTheSameEgressClient(t *testing.T) {
	namespaces := []string{runner.Namespace}
	policyFixture := policyservicetesting.NewWithWorkloadReader(t, policyNamespace, peertls.SessionsURI, peertls.EgressProxyURI, namespaces)
	peer := policyFixture.PeerFor(peertls.EgressProxyURI)
	l := newLabWithPolicy(t, policyFixture, 120*time.Second, 30*time.Second, nil)
	upstream, _ := l.upstream(t, fixtureHost, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "real-secret" {
			t.Error("upstream did not see the Egress credential")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	port := portOf(upstream)
	_, oldTunnel := l.tunnel(t, port, true)
	// Keep the original HTTPS proxy address, trust, and workload certificate in this transport.
	transport := l.clientTransport(l.proxyClientTLS, &tls.Config{RootCAs: l.roots})
	t.Cleanup(transport.CloseIdleConnections)
	httpClient := &http.Client{Transport: transport}
	probe := func(want int) {
		t.Helper()
		response, err := httpClient.Do(request(bounded(t), port, "/allowed", true, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if _, err := io.Copy(io.Discard, response.Body); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != want {
			t.Fatalf("egress request = %s, want %d", response.Status, want)
		}
	}
	probe(http.StatusNoContent)
	if err := l.proxy.Drain(bounded(t)); err != nil {
		t.Fatal(err)
	}
	if err := oldTunnel.Ping(bounded(t)); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("drain did not close the old idle CONNECT tunnel: %v", err)
	}

	connection, err := peer.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	// The same current URI must be refused to a verified service with Identity rights alone.
	if _, err := policyFixture.Policy().ResolveWorkloadCredential(t.Context(), &policypb.ResolveWorkloadCredentialRequest{Uri: l.workload.URI}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted service lookup = %v, want PermissionDenied", err)
	}
	records, err := policyservice.Records(policypb.NewPolicyServiceClient(connection), namespaces)
	if err != nil {
		t.Fatal(err)
	}
	authenticator, err := identity.NewAuthenticator(l.authConfig, records)
	if err != nil {
		t.Fatal(err)
	}
	l.index = policy.NewIndex()
	l.seedEgress()
	l.options.Policy, l.options.Authentication = l.index, authenticator
	l.start(t, l.address)
	probe(http.StatusNoContent)
	decisions := l.records.all()
	last := decisions[len(decisions)-1]
	if last.Subject != (decision.Identity{Name: l.workload.Identity.Name, UID: string(l.workload.Identity.UID)}) || valueOf(last.SourcePodUID) != l.workload.Principal.PodUID {
		t.Fatalf("PolicyService admission lost workload provenance: %+v", last)
	}

	newURI := l.workload.Issue(t, "0123456789abcdef0123456789abcdef")
	probe(http.StatusForbidden)
	newTLS, err := l.proxyCA.Issue(t, newURI).ClientTLSConfig(peertls.EgressProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	newTLS.NextProtos = []string{"http/1.1"}
	_, newTunnel := l.tunnelWith(t, newTLS, port, true, "")
	if got := tunnelStatus(t, newTunnel, port); got != http.StatusNoContent {
		t.Fatalf("replacement credential = %d", got)
	}
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
	if got := tunnelStatus(t, newTunnel, port); got != http.StatusBadGateway {
		t.Fatalf("failed PolicyService connection should deny a still-live credential, got %d", got)
	}
}
