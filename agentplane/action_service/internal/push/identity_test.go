package push

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"
)

func TestTheIdentityReadsAP256KeyInEitherPEMForm(t *testing.T) {
	settings, key, applicationServerKey := settingstest.WebPush(t)
	block, _ := pem.Decode([]byte(key))
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	sec1, err := x509.MarshalECPrivateKey(parsed.(*ecdsa.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	for form, document := range map[string]string{
		"PKCS #8": key,
		"SEC 1":   string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: sec1})),
	} {
		identity, err := NewIdentity(settings, document)
		if err != nil {
			t.Fatalf("%s: %v", form, err)
		}
		if got := identity.ApplicationServerKey(); got != applicationServerKey {
			t.Errorf("%s: application server key %q, want %q", form, got, applicationServerKey)
		}
	}
}

func pemOf(t *testing.T, key any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func TestKeysWebPushCannotRunOnAreRefused(t *testing.T) {
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for name, key := range map[string]string{
		"no key":         "",
		"a key not PEM":  "test-not-a-key",
		"a P-384 key":    pemOf(t, p384),
		"an RSA key":     pemOf(t, rsaKey),
		"a key of bytes": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("test")})),
	} {
		t.Run(name, func(t *testing.T) {
			settings, _, _ := settingstest.WebPush(t)
			if _, err := NewIdentity(settings, key); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestTheIdentitySendsOnlyToReviewedPushServices(t *testing.T) {
	settings, key, _ := settingstest.WebPush(t)
	identity, err := NewIdentity(settings, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{
		"https://push.test/test-subscription",
		"https://PUSH.test/test-subscription",
		"https://push.test:443/test-subscription",
	} {
		if err := identity.CheckEndpoint(endpoint); err != nil {
			t.Errorf("%s: %v", endpoint, err)
		}
	}
	for _, endpoint := range []string{
		"https://unreviewed.test/test-subscription",
		"http://push.test/test-subscription",
		"https://push.test:8443/test-subscription",
		"https://test-user:test-password@push.test/test-subscription",
		"https://push.test/test-subscription#test-fragment",
		"https://push.test:test-port/test-subscription",
		"/test-subscription",
	} {
		if err := identity.CheckEndpoint(endpoint); !errors.Is(err, ErrUnsupportedEndpoint) {
			t.Errorf("%s: %v, want ErrUnsupportedEndpoint", endpoint, err)
		}
	}
}
