// Package authtest serves a signed OIDC provider for App browser-login tests.
package authtest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// The relying-party credentials the Provider accepts.
const (
	ClientID     = "agentplane-test-client"
	ClientSecret = "agentplane-test-client-secret"
)

// Failure names the defect the Provider builds into the next ID token.
type Failure string

const (
	FailureIssuer    Failure = "issuer"
	FailureAudience  Failure = "audience"
	FailureParty     Failure = "azp"
	FailureExpired   Failure = "expired"
	FailureSubject   Failure = "subject"
	FailureNonce     Failure = "nonce"
	FailureSignature Failure = "signature"
)

// Identity is the operator the Provider signs in.
type Identity struct {
	Subject  string
	Username string
}

type authorization struct {
	identity    Identity
	nonce       string
	challenge   string
	redirectURI string
	failure     Failure
	tokenStatus int
}

// Provider is an HTTPS OIDC issuer with PKCE authorization codes and RS256 ID tokens. It signs in
// test-operator (subject oidc-subject) until SetNext names another Identity.
type Provider struct {
	t         *testing.T
	server    *httptest.Server
	client    *http.Client
	signing   *rsa.PrivateKey
	wrongSign *rsa.PrivateKey

	mu                  sync.Mutex
	nextIdentity        Identity
	nextFailure         Failure
	nextTokenStatus     int
	lastAuthorization   url.Values
	lastVerifier        string
	authorizations      map[string]authorization
	exchangeBarrier     int
	exchangeCount       int
	exchangesAllArrived chan struct{}
}

func NewProvider(t *testing.T) *Provider {
	t.Helper()
	signing, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	wrongSigning, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	provider := &Provider{
		t: t, signing: signing, wrongSign: wrongSigning,
		nextIdentity:   Identity{Subject: "oidc-subject", Username: "test-operator"},
		authorizations: make(map[string]authorization),
	}
	provider.server = httptest.NewTLSServer(http.HandlerFunc(provider.serveHTTP))
	provider.client = provider.server.Client()
	provider.client.Timeout = 20 * time.Second
	provider.client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	t.Cleanup(provider.server.Close)
	return provider
}

// Issuer is the Provider's issuer URL.
func (p *Provider) Issuer() string { return p.server.URL }

// Client trusts the Provider's TLS certificate and does not follow redirects.
func (p *Provider) Client() *http.Client { return p.client }

func (p *Provider) serveHTTP(w http.ResponseWriter, r *http.Request) {
	issuer := p.Issuer()
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
			"token_endpoint": issuer + "/token", "jwks_uri": issuer + "/jwks",
			"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	case "/jwks":
		writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{publicJWK(&p.signing.PublicKey)}})
	case "/authorize":
		p.authorize(w, r)
	case "/token":
		p.exchange(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if query.Get("response_type") != "code" || query.Get("client_id") != ClientID ||
		query.Get("state") == "" || query.Get("nonce") == "" || query.Get("code_challenge_method") != "S256" ||
		query.Get("code_challenge") == "" || query.Get("redirect_uri") == "" {
		http.Error(w, "invalid authorization request", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	p.lastAuthorization = query
	code := fmt.Sprintf("authorization-code-%d", len(p.authorizations)+1)
	p.authorizations[code] = authorization{
		identity: p.nextIdentity, nonce: query.Get("nonce"), challenge: query.Get("code_challenge"),
		redirectURI: query.Get("redirect_uri"), failure: p.nextFailure, tokenStatus: p.nextTokenStatus,
	}
	p.mu.Unlock()
	callback, err := url.Parse(query.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "invalid redirect URI", http.StatusBadRequest)
		return
	}
	callbackQuery := callback.Query()
	callbackQuery.Set("code", code)
	callbackQuery.Set("state", query.Get("state"))
	callback.RawQuery = callbackQuery.Encode()
	http.Redirect(w, r, callback.String(), http.StatusFound)
}

func (p *Provider) exchange(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid token request", http.StatusBadRequest)
		return
	}
	code := r.Form.Get("code")
	verifier := r.Form.Get("code_verifier")
	p.mu.Lock()
	authorization, exists := p.authorizations[code]
	p.lastVerifier = verifier
	barrier := p.exchangeBarrier
	if barrier > 0 {
		p.exchangeCount++
		if p.exchangeCount == barrier {
			close(p.exchangesAllArrived)
		}
	}
	arrived := p.exchangesAllArrived
	p.mu.Unlock()
	if !exists {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	if authorization.tokenStatus != 0 {
		writeJSON(w, authorization.tokenStatus, map[string]string{
			"error": "provider_refused", "error_description": "test-private-provider-response",
		})
		return
	}
	if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("redirect_uri") != authorization.redirectURI ||
		!validClientAuthentication(r) || !ValidPKCE(verifier, authorization.challenge) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	if barrier > 0 {
		select {
		case <-arrived:
		case <-r.Context().Done():
			return
		case <-time.After(15 * time.Second):
			p.t.Errorf("token requests did not reach callback barrier of %d", barrier)
			http.Error(w, "test callback barrier timed out", http.StatusGatewayTimeout)
			return
		}
	}
	idToken, err := p.signIDToken(authorization)
	if err != nil {
		p.t.Errorf("sign test ID token: %v", err)
		http.Error(w, "test token signing failed", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": "test-access-token", "refresh_token": "test-refresh-token",
		"token_type": "Bearer", "expires_in": 3600, "id_token": idToken,
	})
}

func (p *Provider) signIDToken(authorization authorization) (string, error) {
	claims := map[string]any{
		"iss": p.Issuer(), "sub": authorization.identity.Subject, "aud": ClientID,
		"azp": ClientID, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		"nonce": authorization.nonce, "preferred_username": authorization.identity.Username,
	}
	key := p.signing
	switch authorization.failure {
	case FailureIssuer:
		claims["iss"] = "https://wrong-issuer.invalid"
	case FailureAudience:
		claims["aud"] = "wrong-client"
	case FailureParty:
		claims["azp"] = "wrong-client"
	case FailureExpired:
		claims["exp"] = time.Now().Add(-time.Minute).Unix()
	case FailureSubject:
		claims["sub"] = ""
	case FailureNonce:
		claims["nonce"] = "wrong-nonce"
	case FailureSignature:
		key = p.wrongSign
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithHeader(jose.HeaderKey("kid"), "oidc-test-key"))
	if err != nil {
		return "", err
	}
	return jwt.Signed(signer).Claims(claims).Serialize()
}

// SetNext chooses the operator, ID token defect and token endpoint refusal status for later
// authorizations; empty failure and zero tokenStatus sign a valid token.
func (p *Provider) SetNext(identity Identity, failure Failure, tokenStatus int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextIdentity, p.nextFailure, p.nextTokenStatus = identity, failure, tokenStatus
}

// SetExchangeBarrier holds token exchanges until count of them have arrived.
func (p *Provider) SetExchangeBarrier(count int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exchangeBarrier = count
	p.exchangeCount = 0
	p.exchangesAllArrived = make(chan struct{})
}

// AuthorizationParameters is the query of the latest authorization request.
func (p *Provider) AuthorizationParameters() url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastAuthorization
}

// Verifier is the PKCE verifier of the latest token exchange.
func (p *Provider) Verifier() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastVerifier
}

// AuthorizationRedirect follows the App's authorization URL to the Provider and returns the
// callback URL it redirects the browser to.
func (p *Provider) AuthorizationRedirect(t *testing.T, authorizationURL string) string {
	t.Helper()
	response, err := p.client.Get(authorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("provider authorization status = %d, want 302: %s", response.StatusCode, body)
	}
	callback := response.Header.Get("Location")
	if callback == "" {
		t.Fatal("provider authorization response omitted callback URL")
	}
	return callback
}

func validClientAuthentication(r *http.Request) bool {
	id, secret, ok := r.BasicAuth()
	if ok {
		return id == ClientID && secret == ClientSecret
	}
	return r.Form.Get("client_id") == ClientID && r.Form.Get("client_secret") == ClientSecret
}

// ValidPKCE reports whether verifier is a well-formed S256 PKCE verifier for challenge.
func ValidPKCE(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:]) == challenge
}

func publicJWK(key *rsa.PublicKey) jose.JSONWebKey {
	return jose.JSONWebKey{Key: key, KeyID: "oidc-test-key", Algorithm: string(jose.RS256), Use: "sig"}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
