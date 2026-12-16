// Package auth implements Agentplane's operator authentication boundary.
package auth

import (
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
	"google.golang.org/protobuf/types/known/durationpb"
)

const (
	secureCookieName   = "__Host-agentplane_session"
	insecureCookieName = "agentplane_session"
	pendingLoginTTL    = 10 * time.Minute
)

// OIDCConfig contains the relying-party settings and browser-session policy. Session durations
// use their configured defaults. TokenRenewBeforeSeconds intentionally accepts zero.
type OIDCConfig struct {
	Issuer                     string
	ClientID                   string
	ClientSecret               string
	SessionSecret              string
	PublicBaseURL              string
	SessionMaxSeconds          int
	SessionIdleSeconds         int
	SessionActivityStepSeconds int
	TokenRenewBeforeSeconds    int
	// StaticKeys verify bearer ID tokens in place of the issuer's discovered keys.
	StaticKeys []ed25519.PublicKey
}

// RedirectURI is the fixed public callback registered with the identity provider.
func (c OIDCConfig) RedirectURI() string {
	return strings.TrimRight(c.PublicBaseURL, "/") + "/auth/callback"
}

// CookieName is __Host-prefixed whenever the public origin uses HTTPS.
func (c OIDCConfig) CookieName() string {
	if strings.HasPrefix(c.PublicBaseURL, "https://") {
		return secureCookieName
	}
	return insecureCookieName
}

// Secure reports whether the browser cookie must be sent only over HTTPS.
func (c OIDCConfig) Secure() bool { return strings.HasPrefix(c.PublicBaseURL, "https://") }

// LoadOIDC overlays explicit credential inputs onto the settings file's oidc section. It returns nil,nil when the
// feature is wholly unconfigured and an error for partial or invalid configuration.
func LoadOIDC(settings *appconfig.Oidc) (*OIDCConfig, error) {
	secretNames := []string{
		"AGENTPLANE_OIDC_CLIENT_ID", "AGENTPLANE_OIDC_CLIENT_SECRET", "AGENTPLANE_OIDC_SESSION_SECRET",
	}
	secrets := make([]string, len(secretNames))
	anySecretPresent := false
	for index, name := range secretNames {
		value, present := os.LookupEnv(name)
		secrets[index] = value
		anySecretPresent = anySecretPresent || present
	}
	if settings == nil && !anySecretPresent {
		return nil, nil
	}
	if settings == nil {
		return nil, errors.New("OIDC Secret inputs require the oidc settings section in AGENTPLANE_CONFIG_FILE")
	}
	for index, value := range secrets {
		if value == "" {
			return nil, fmt.Errorf("%s is required when oidc is configured", secretNames[index])
		}
	}
	c := &OIDCConfig{
		Issuer: settings.GetIssuer(), ClientID: secrets[0], ClientSecret: secrets[1], SessionSecret: secrets[2],
		PublicBaseURL:              settings.GetPublicBaseUrl(),
		SessionMaxSeconds:          wholeSeconds(settings.GetSessionMax(), settings.GetSessionMaxSeconds()),
		SessionIdleSeconds:         wholeSeconds(settings.GetSessionIdle(), settings.GetSessionIdleSeconds()),
		SessionActivityStepSeconds: wholeSeconds(settings.GetSessionActivityStep(), settings.GetSessionActivityStepSeconds()),
		TokenRenewBeforeSeconds:    wholeSeconds(settings.GetTokenRenewBefore(), settings.GetTokenRenewBeforeSeconds()),
	}
	keys, err := staticKeys(settings.GetIssuer(), settings.GetStaticEd25519Keys())
	if err != nil {
		return nil, err
	}
	c.StaticKeys = keys
	if err := c.validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// wholeSeconds resolves an oidc duration from its Duration field or the deprecated seconds field beside it.
func wholeSeconds(value *durationpb.Duration, legacySeconds int32) int {
	return int(protosettings.Duration(value, time.Duration(legacySeconds)*time.Second) / time.Second)
}

// staticKeys decodes keys pinned for a test issuer. Only an issuer under the reserved `.test` domain
// (RFC 6761) may pin keys, so no setting can make the app trust a key for a real issuer, the
// production one included; a real issuer's keys come from its discovery document.
func staticKeys(issuer string, encoded []string) ([]ed25519.PublicKey, error) {
	if len(encoded) == 0 {
		return nil, nil
	}
	parsed, err := url.Parse(issuer)
	if err != nil || !strings.HasSuffix(parsed.Hostname(), ".test") {
		return nil, errors.New("oidc.static_ed25519_keys requires an issuer under the reserved .test domain")
	}
	keys := make([]ed25519.PublicKey, 0, len(encoded))
	for _, value := range encoded {
		key, err := base64.RawURLEncoding.DecodeString(value)
		if err != nil || len(key) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("oidc.static_ed25519_keys entry %q is not an unpadded base64url Ed25519 public key", value)
		}
		keys = append(keys, key)
	}
	return keys, nil
}

func (c OIDCConfig) validate() error {
	if c.Issuer == "" || c.ClientID == "" || c.ClientSecret == "" || c.SessionSecret == "" || c.PublicBaseURL == "" {
		return errors.New("OIDC issuer, client ID, client secret, session secret, and public base URL are required")
	}
	issuer, err := url.Parse(c.Issuer)
	if err != nil || issuer.Scheme != "https" || issuer.Host == "" {
		return errors.New("OIDC issuer must be an absolute HTTPS URL")
	}
	base, err := url.Parse(c.PublicBaseURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.RawQuery != "" || base.Fragment != "" {
		return errors.New("OIDC public base URL must be an HTTP(S) origin without query or fragment")
	}
	if c.SessionMaxSeconds < 0 || c.SessionIdleSeconds < 0 || c.SessionActivityStepSeconds < 0 || c.TokenRenewBeforeSeconds < 0 {
		return errors.New("OIDC session settings must be non-negative")
	}
	return nil
}

func (c OIDCConfig) withDefaults() OIDCConfig {
	if c.SessionMaxSeconds == 0 {
		c.SessionMaxSeconds = 604800
	}
	if c.SessionIdleSeconds == 0 {
		c.SessionIdleSeconds = 86400
	}
	if c.SessionActivityStepSeconds == 0 {
		c.SessionActivityStepSeconds = 300
	}
	return c
}

// Config wires persistence and OIDC into an Auth instance.
type Config struct {
	OIDC                  *OIDCConfig
	Database              *sql.DB
	StoreFederationTokens bool
	HTTPClient            *http.Client
	SessionChanges        ChangeSource
}

// ChangeSource observes committed browser-session deletions for the app's auth boundary.
type ChangeSource interface {
	Subscribe(channels ...string) (<-chan struct{}, func(), error)
}

type openID struct {
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	oauth    oauth2.Config
}
