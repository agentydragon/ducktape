// Package peertlstesting creates short-lived mTLS fixtures for tests.
package peertlstesting

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
)

// CA is a test certificate authority whose own certificate is written to RootFile.
type CA struct {
	certificate *x509.Certificate
	privateKey  *ecdsa.PrivateKey
	// chain is appended to every leaf's tls.crt: the intermediates up to, not including, the root.
	chain    []byte
	RootFile string
}

// NewCA creates an ephemeral ECDSA root CA for one test.
func NewCA(t *testing.T) *CA {
	t.Helper()
	now := time.Now().UTC()
	return NewCAWithValidity(t, now.Add(-time.Minute), now.Add(24*time.Hour))
}

// NewCAWithValidity creates an ephemeral root with explicit validity bounds.
// It supports expiration checks without making the normal fixture time-sensitive.
func NewCAWithValidity(t *testing.T, notBefore, notAfter time.Time) *CA {
	t.Helper()
	return newCA(t, nil, notBefore, notAfter)
}

// Intermediate creates a CA that ca signs. Its leaves carry the intermediate in
// tls.crt, as cert-manager writes them, so they verify against either ca's
// RootFile or the intermediate's own RootFile alone.
func (ca *CA) Intermediate(t *testing.T) *CA {
	t.Helper()
	now := time.Now().UTC()
	return newCA(t, ca, now.Add(-time.Minute), now.Add(24*time.Hour))
}

func newCA(t *testing.T, parent *CA, notBefore, notAfter time.Time) *CA {
	t.Helper()
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test CA key: %v", err)
	}
	serial, err := randomSerial()
	if err != nil {
		t.Fatalf("generate test CA serial: %v", err)
	}
	name := "runner transport test CA"
	if parent != nil {
		name = "runner transport test intermediate CA"
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	issuer, signer := template, privateKey
	if parent != nil {
		issuer, signer = parent.certificate, parent.privateKey
	}
	der, err := x509.CreateCertificate(rand.Reader, template, issuer, &privateKey.PublicKey, signer)
	if err != nil {
		t.Fatalf("create test CA certificate: %v", err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse test CA certificate: %v", err)
	}
	encoded := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	rootFile := filepath.Join(t.TempDir(), "ca.pem")
	writeFile(t, rootFile, encoded, 0o644)
	ca := &CA{certificate: certificate, privateKey: privateKey, RootFile: rootFile}
	if parent != nil {
		ca.chain = append(append([]byte(nil), encoded...), parent.chain...)
	}
	return ca
}

// Issue creates a dual-use client/server certificate for uri and returns the
// file-backed credentials consumed by peertls.Config.
func (ca *CA) Issue(t *testing.T, uri string) peertls.Config {
	t.Helper()
	return ca.IssueWithUsage(t, uri, x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth)
}

// IssueClientTLS issues a fresh service identity and pins its peer to serverURI.
func (ca *CA) IssueClientTLS(t *testing.T, clientURI, serverURI string) *peertls.ClientTLS {
	t.Helper()
	return ClientTLS(ca.Issue(t, clientURI), clientURI, serverURI)
}

// ClientTLS uses an existing leaf, for example when a service presents the
// same certificate on its listener and its outgoing connections.
func ClientTLS(leaf peertls.Config, clientURI, serverURI string) *peertls.ClientTLS {
	return &peertls.ClientTLS{
		CAFile: leaf.CAFile, ServerURI: serverURI,
		CertFile: leaf.CertFile, KeyFile: leaf.KeyFile, ClientURI: clientURI,
	}
}

// ClientTLSConfig is c as a settings block. Empty fields stay unset, so a server-only block keeps no client identity.
func ClientTLSConfig(c *peertls.ClientTLS) *peertlsconfig.ClientTLS {
	optional := func(value string) *string {
		if value == "" {
			return nil
		}
		return &value
	}
	return &peertlsconfig.ClientTLS{
		CaFile: optional(c.CAFile), ServerUri: optional(c.ServerURI), CertFile: optional(c.CertFile),
		KeyFile: optional(c.KeyFile), ClientUri: optional(c.ClientURI),
	}
}

// LoadCertificate loads a test certificate and parses its leaf for assertions
// that need to inspect or customize the presented TLS certificate.
func LoadCertificate(t testing.TB, files peertls.Config) tls.Certificate {
	t.Helper()
	pair, err := tls.LoadX509KeyPair(files.CertFile, files.KeyFile)
	if err != nil {
		t.Fatalf("load test certificate and key: %v", err)
	}
	if len(pair.Certificate) == 0 {
		t.Fatal("test certificate has no leaf certificate")
	}
	if pair.Leaf == nil {
		pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			t.Fatalf("parse test leaf certificate: %v", err)
		}
	}
	return pair
}

// PeerContext creates a server-side peer context for a certificate that has
// actually verified against files.CAFile for client authentication. Use real
// TLS connections for tests of handshake and rejection behavior.
func PeerContext(t testing.TB, ctx context.Context, files peertls.Config) context.Context {
	t.Helper()
	pair := LoadCertificate(t, files)
	rootPEM, err := os.ReadFile(files.CAFile)
	if err != nil {
		t.Fatalf("read test certificate authority: %v", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(rootPEM) {
		t.Fatal("test certificate authority contained no certificates")
	}
	intermediates := x509.NewCertPool()
	for _, der := range pair.Certificate[1:] {
		certificate, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatalf("parse test intermediate certificate: %v", err)
		}
		intermediates.AddCert(certificate)
	}
	verifiedChains, err := pair.Leaf.Verify(x509.VerifyOptions{
		Roots: roots, Intermediates: intermediates,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	if err != nil {
		t.Fatalf("verify test peer certificate: %v", err)
	}
	return peer.NewContext(ctx, &peer.Peer{AuthInfo: credentials.TLSInfo{State: tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{pair.Leaf}, VerifiedChains: verifiedChains,
	}}})
}

// Connect presents a fresh certificate for clientURI, pins the peer to serverURI,
// and closes the gRPC connection at test cleanup.
func (ca *CA) Connect(t *testing.T, address, clientURI, serverURI string, options ...grpc.DialOption) *grpc.ClientConn {
	t.Helper()
	creds, err := ca.Issue(t, clientURI).ClientCredentials(serverURI)
	if err != nil {
		t.Fatal(err)
	}
	return grpcserver.NewClient(t, address, append(options, grpc.WithTransportCredentials(creds))...)
}

// IssueWithUsage creates a certificate with explicit extended key usages. It
// lets tests verify that client and server authentication require the intended
// usage instead of accepting an unconstrained certificate.
func (ca *CA) IssueWithUsage(t *testing.T, rawURI string, usages ...x509.ExtKeyUsage) peertls.Config {
	t.Helper()
	now := time.Now().UTC()
	return ca.IssueWithValidity(t, rawURI, now.Add(-time.Minute), now.Add(24*time.Hour), usages...)
}

// IssueWithValidity creates a leaf with explicit validity bounds and EKUs.
func (ca *CA) IssueWithValidity(
	t *testing.T,
	rawURI string,
	notBefore, notAfter time.Time,
	usages ...x509.ExtKeyUsage,
) peertls.Config {
	t.Helper()
	identity, err := url.Parse(rawURI)
	if err != nil || identity.Scheme == "" || identity.Host == "" {
		t.Fatalf("parse test identity URI %q: %v", rawURI, err)
	}
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test leaf key: %v", err)
	}
	serial, err := randomSerial()
	if err != nil {
		t.Fatalf("generate test leaf serial: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: rawURI},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           append([]x509.ExtKeyUsage(nil), usages...),
		URIs:                  []*url.URL{identity},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.certificate, &privateKey.PublicKey, ca.privateKey)
	if err != nil {
		t.Fatalf("create test leaf certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(privateKey)
	if err != nil {
		t.Fatalf("marshal test leaf key: %v", err)
	}
	directory := t.TempDir()
	certFile := filepath.Join(directory, "tls.crt")
	keyFile := filepath.Join(directory, "tls.key")
	writeFile(t, certFile, append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), ca.chain...), 0o644)
	writeFile(t, keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600)
	return peertls.Config{CertFile: certFile, KeyFile: keyFile, CAFile: ca.RootFile}
}

func randomSerial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
}

func writeFile(t *testing.T, path string, contents []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, contents, mode); err != nil {
		t.Fatalf("write test certificate file %s: %v", path, err)
	}
}

func ReplaceFile(t *testing.T, path string, contents []byte) {
	t.Helper()
	temporary := filepath.Join(filepath.Dir(path), "rotated-"+filepath.Base(path))
	if err := os.WriteFile(temporary, contents, 0o600); err != nil {
		t.Fatalf("write replacement file: %v", err)
	}
	if err := os.Rename(temporary, path); err != nil {
		t.Fatalf("replace file: %v", err)
	}
}

// RotateLeaf replaces each file by rename, as a projected volume changes
// inodes. The trust bundle can rotate independently.
func RotateLeaf(t *testing.T, current, replacement peertls.Config) {
	t.Helper()
	copyFile(t, replacement.CertFile, current.CertFile)
	copyFile(t, replacement.KeyFile, current.KeyFile)
}

func copyFile(t *testing.T, source, destination string) {
	t.Helper()
	contents, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	ReplaceFile(t, destination, contents)
}

func WorkloadURI(t *testing.T, credentialID string) string {
	t.Helper()
	uri, err := workloadid.ID{Namespace: "agent-ns", Name: "environment-uid", CredentialID: credentialID}.URI()
	if err != nil {
		t.Fatal(err)
	}
	return uri
}
