// Package push notifies an operator's browsers over Web Push while Action requests wait for a Decision, and keeps the
// subscriptions the browsers register.
//
// Delivery reconciles from the tables: each subscription's ledger (`action_push_delivery`) records what its browser was
// last told of each request, and a pass compares it with the requests awaiting a Decision, which it reads through
// store.Store.Approvals alone. webpush-go signs the VAPID header (RFC 8292) and encrypts the payload (RFC 8291,
// `aes128gcm`); the HTTP send runs with no transaction open.
package push

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"net/url"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
)

// ErrUnsupportedEndpoint is a push endpoint that is not an HTTPS URL of a configured push service.
var ErrUnsupportedEndpoint = errors.New("push endpoint is not an HTTPS URL of a configured push service")

// Identity is the service's VAPID identity and the push services it sends to.
type Identity struct {
	// privateKey and publicKey are the VAPID key pair, as webpush-go reads them: unpadded base64url of the private
	// scalar and of the uncompressed public point.
	privateKey, publicKey string
	// subscriber is Subject as webpush-go reads it, which prefixes `mailto:` to any value not an `https:` URI.
	subscriber string
	hosts      map[string]struct{}
}

// NewIdentity is the identity the `web_push` settings and the VAPID private key name. The key is a Secret, supplied as
// AGENTPLANE_ACTIONS_WEB_PUSH__PRIVATE_KEY_PEM: a P-256 private key, PKCS #8 or SEC 1. Errors name the setting, never
// its value.
func NewIdentity(settings *actionconfig.WebPush, privateKeyPEM string) (*Identity, error) {
	if privateKeyPEM == "" {
		return nil, errors.New("web_push.private_key_pem is required")
	}
	key, err := parsePrivateKey(privateKeyPEM)
	if err != nil {
		return nil, err
	}
	exchange, err := key.ECDH()
	if err != nil {
		return nil, errors.New("web_push.private_key_pem is not a P-256 private key")
	}
	hosts := make(map[string]struct{}, len(settings.GetAllowedPushHosts()))
	for _, host := range settings.GetAllowedPushHosts() {
		hosts[host] = struct{}{}
	}
	return &Identity{
		privateKey: base64.RawURLEncoding.EncodeToString(exchange.Bytes()),
		publicKey:  base64.RawURLEncoding.EncodeToString(exchange.PublicKey().Bytes()),
		subscriber: strings.TrimPrefix(settings.GetSubject(), "mailto:"),
		hosts:      hosts,
	}, nil
}

// parsePrivateKey reads a PEM P-256 private key, PKCS #8 or SEC 1.
func parsePrivateKey(document string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(document))
	if block == nil {
		return nil, errors.New("web_push.private_key_pem is not PEM")
	}
	var key *ecdsa.PrivateKey
	if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		key, _ = parsed.(*ecdsa.PrivateKey)
	} else if key, err = x509.ParseECPrivateKey(block.Bytes); err != nil {
		return nil, errors.New("web_push.private_key_pem is not a PKCS #8 or SEC 1 private key")
	}
	if key == nil || key.Curve != elliptic.P256() {
		return nil, errors.New("web_push.private_key_pem is not a P-256 private key")
	}
	return key, nil
}

// ApplicationServerKey is the key a browser subscribes with: unpadded base64url of the uncompressed public point.
func (i *Identity) ApplicationServerKey() string { return i.publicKey }

// CheckEndpoint refuses an endpoint the service will not send to: one that is not HTTPS on the default port, names an
// unreviewed host, or carries credentials or a fragment.
func (i *Identity) CheckEndpoint(endpoint string) error {
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Fragment != "" {
		return ErrUnsupportedEndpoint
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return ErrUnsupportedEndpoint
	}
	if _, reviewed := i.hosts[strings.ToLower(parsed.Hostname())]; !reviewed {
		return ErrUnsupportedEndpoint
	}
	return nil
}
