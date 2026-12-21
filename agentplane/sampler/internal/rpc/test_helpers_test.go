package rpc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
)

func serviceContext(t *testing.T, caller string) context.Context {
	t.Helper()
	ca := transporttesting.NewCA(t)
	files := ca.Issue(t, caller)
	certificate, err := tls.LoadX509KeyPair(files.CertFile, files.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	raw, err := os.ReadFile(ca.RootFile)
	if err != nil || !roots.AppendCertsFromPEM(raw) {
		t.Fatalf("roots: %v", err)
	}
	chains, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	if err != nil {
		t.Fatal(err)
	}
	return peer.NewContext(t.Context(), &peer.Peer{AuthInfo: credentials.TLSInfo{State: tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{leaf}, VerifiedChains: chains,
	}}})
}

func fixtureSettings() samplersettings.Settings {
	config := testsupport.Settings()
	config.ServiceCallers = []string{peertls.SessionsURI}
	return samplersettings.Settings{Settings: config}
}
